package webimport

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
)

const (
	QueueTranslate = "translate"
	QueueVoice     = "voice"
)

var ErrUnknownQueue = errors.New("webimport: no such queue")

type QueueEntry struct {
	Kind  string
	Key   int
	Book  Imported
	Voice VoiceQueued
}

func (e QueueEntry) BookID() string {
	if e.Kind == QueueVoice {
		return e.Voice.BookID
	}
	return e.Book.BookID
}

func queueKey(k int) int {
	if k == 0 {
		return math.MaxInt
	}
	return k
}

func (im *Importer) Queue(ctx context.Context) ([]QueueEntry, error) {
	translation, err := im.TranslationQueue(ctx)
	if err != nil {
		return nil, err
	}
	voice, err := im.VoiceQueue(ctx)
	if err != nil {
		return nil, err
	}
	var out []QueueEntry
	for _, it := range translation {
		out = append(out, QueueEntry{Kind: QueueTranslate, Key: it.Priority, Book: it})
	}
	for _, v := range voice {
		out = append(out, QueueEntry{Kind: QueueVoice, Key: v.Priority, Voice: v})
	}
	slices.SortStableFunc(out, func(a, b QueueEntry) int { return cmp.Compare(queueKey(a.Key), queueKey(b.Key)) })
	return out, nil
}

func (im *Importer) MoveInQueue(ctx context.Context, kind, bookID string, up bool) error {
	if kind != QueueTranslate && kind != QueueVoice {
		return ErrUnknownQueue
	}
	queue, err := im.Queue(ctx)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(queue, func(e QueueEntry) bool { return e.Kind == kind && e.BookID() == bookID })
	if at < 0 {
		return ErrNotImported
	}
	other := at + 1
	if up {
		other = at - 1
	}
	if other < 0 || other >= len(queue) {
		return nil
	}
	type slot struct {
		kind, book string
		id         int64
		key        int
	}
	defer im.poke()
	return im.store.Tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			select w.source_book_id, coalesce(sb.book_id, ''), w.priority, w.voice_priority
			from web_imports w join source_books sb on sb.id = w.source_book_id`)
		if err != nil {
			return err
		}
		var slots []slot
		for rows.Next() {
			var id int64
			var book string
			var p, vp int
			if err := rows.Scan(&id, &book, &p, &vp); err != nil {
				_ = rows.Close()
				return err
			}
			slots = append(slots, slot{QueueTranslate, book, id, p})
			if vp > 0 || slices.ContainsFunc(queue, func(e QueueEntry) bool { return e.Kind == QueueVoice && e.BookID() == book }) {
				slots = append(slots, slot{QueueVoice, book, id, vp})
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		slices.SortStableFunc(slots, func(a, b slot) int {
			return cmp.Or(cmp.Compare(queueKey(a.key), queueKey(b.key)), cmp.Compare(a.id, b.id), cmp.Compare(b.kind, a.kind))
		})
		find := func(e QueueEntry) int {
			return slices.IndexFunc(slots, func(s slot) bool { return s.kind == e.Kind && s.book == e.BookID() })
		}
		a, b := find(queue[at]), find(queue[other])
		if a < 0 || b < 0 {
			return ErrNotImported
		}
		slots[a], slots[b] = slots[b], slots[a]
		for n, s := range slots {
			column := "priority"
			if s.kind == QueueVoice {
				column = "voice_priority"
			}
			if _, err := tx.ExecContext(ctx, `update web_imports set `+column+` = ? where source_book_id = ?`, n+1, s.id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (im *Importer) queueVoice(ctx context.Context, bookID string) error {
	_, err := im.store.Writer().ExecContext(ctx, `
		update web_imports
		set voice_priority = (select max(max(priority), max(voice_priority)) + 1 from web_imports)
		where voice_priority = 0 and source_book_id in (select id from source_books where book_id = ?)`, bookID)
	return err
}

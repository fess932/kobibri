package webimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/fess932/kobibri/internal/audiobook"
	"github.com/fess932/kobibri/internal/events"
)

const (
	voiceCandidates = 6
	markupAhead     = 10
	voiceRetry      = 5 * time.Minute
)

var (
	ErrVoiceOff      = errors.New("webimport: voicing is not set up")
	ErrNoBookVoice   = errors.New("webimport: the book has no voice yet")
	ErrNotTranslated = errors.New("webimport: the chapter is not translated yet")
)

type voicing struct {
	mu       sync.Mutex
	making   map[string]bool
	failed   map[string]string
	failedAt time.Time
	now      *VoiceProgress
	took     map[string]time.Duration
}

type VoiceProgress struct {
	BookID     string
	Title      string
	Chapter    int
	Voiced     int
	Chapters   int
	Phase      string
	Part       int
	Parts      int
	Since      time.Time
	PerChapter time.Duration
}

func (v VoiceProgress) VoicedPercent() int {
	if v.Chapters == 0 {
		return 0
	}
	return v.Voiced * 100 / v.Chapters
}

func (im *Importer) Voicing() *VoiceProgress {
	im.voice.mu.Lock()
	defer im.voice.mu.Unlock()
	if im.voice.now == nil {
		return nil
	}
	v := *im.voice.now
	return &v
}

func (im *Importer) setVoicing(update func(v *VoiceProgress)) {
	im.voice.mu.Lock()
	if im.voice.now != nil {
		update(im.voice.now)
	}
	im.voice.mu.Unlock()
	im.events.Publish(events.Imports)
}

type VoiceState struct {
	Enabled    bool
	Voice      *audiobook.Voice
	Library    []audiobook.Voice
	Candidates []int
	Making     bool
	Failed     string
	Voicing    bool
	Voiced     map[int]bool
	Wanted     map[int]bool
	Now        int
	Chapter    string
}

func (im *Importer) Voices() *audiobook.Library { return im.library }

func (im *Importer) VoiceState(ctx context.Context, bookID string) (VoiceState, error) {
	if im.tts == nil {
		return VoiceState{}, nil
	}
	st := VoiceState{Enabled: true, Voiced: map[int]bool{}, Wanted: map[int]bool{}}
	lib, err := im.library.Voices()
	if err != nil {
		return st, err
	}
	st.Library = lib
	if id := im.library.BookVoice(bookID); id != "" {
		if v, err := im.library.Voice(id); err == nil {
			st.Voice = &v
		}
	}
	st.Candidates = im.library.Candidates(bookID)
	im.voice.mu.Lock()
	st.Making, st.Failed = im.voice.making[bookID], im.voice.failed[bookID]
	if now := im.voice.now; now != nil {
		st.Chapter = fmt.Sprintf("%s · %d", now.Title, now.Chapter)
		if now.BookID == bookID {
			st.Now = now.Chapter
		}
	}
	im.voice.mu.Unlock()
	err = im.store.Reader().QueryRowContext(ctx, `
		select w.voiced from web_imports w join source_books sb on sb.id = w.source_book_id
		where sb.book_id = ? limit 1`, bookID).Scan(&st.Voicing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return st, err
	}
	entries, _ := os.ReadDir(filepath.Join(im.library.BookDir(bookID), "chapters"))
	for _, e := range entries {
		var n int
		var ext string
		if _, err := fmt.Sscanf(e.Name(), "%05d.%s", &n, &ext); err == nil {
			switch ext {
			case "opus", "wav":
				st.Voiced[n] = true
			case "want":
				st.Wanted[n] = true
			}
		}
	}
	return st, nil
}

func (im *Importer) MakeVoices(ctx context.Context, bookID string) error {
	if im.tts == nil {
		return ErrVoiceOff
	}
	pub, err := im.Publication(ctx, bookID)
	if err != nil {
		return err
	}
	im.voice.mu.Lock()
	if im.voice.making[bookID] {
		im.voice.mu.Unlock()
		return nil
	}
	im.voice.making[bookID] = true
	delete(im.voice.failed, bookID)
	im.voice.mu.Unlock()
	im.events.Publish(events.Imports)

	sample := audiobook.Sample(pub.Description + " " + pub.Title + ".")
	first := 1
	if seeds := im.library.Candidates(bookID); len(seeds) > 0 {
		first = seeds[len(seeds)-1] + 1
	}
	go func() {
		ctx := context.WithoutCancel(ctx)
		err := im.makeVoices(ctx, bookID, sample, first)
		im.voice.mu.Lock()
		delete(im.voice.making, bookID)
		if err != nil {
			im.voice.failed[bookID] = err.Error()
		}
		im.voice.mu.Unlock()
		im.events.Publish(events.Imports)
	}()
	return nil
}

func (im *Importer) makeVoices(ctx context.Context, bookID, sample string, first int) error {
	im.translating.Lock()
	defer im.translating.Unlock()
	for seed := first; seed < first+voiceCandidates; seed++ {
		wav, err := im.tts.Voice(ctx, sample, seed)
		if err != nil {
			slog.Warn("making a voice", "book", bookID, "seed", seed, "err", err)
			return err
		}
		if d, _ := audiobook.Duration(wav); d > audiobook.MaxReference {
			slog.Info("a voice came out too long for a reference", "book", bookID, "seed", seed, "took", d)
			continue
		}
		if err := im.library.SaveCandidate(bookID, seed, wav, sample); err != nil {
			return err
		}
		im.events.Publish(events.Imports)
	}
	return nil
}

func (im *Importer) KeepCandidate(ctx context.Context, bookID string, seed int) error {
	pub, err := im.Publication(ctx, bookID)
	if err != nil {
		return err
	}
	id, err := im.library.KeepCandidate(bookID, seed, fmt.Sprintf("%s · %d", pub.Title, seed))
	if err != nil {
		return err
	}
	return im.UseVoice(bookID, id)
}

func (im *Importer) UseVoice(bookID, voiceID string) error {
	if err := im.library.SetBookVoice(bookID, voiceID); err != nil {
		return err
	}
	im.events.Publish(events.Imports)
	im.poke()
	return nil
}

func (im *Importer) SetVoicing(ctx context.Context, bookID string, on bool) error {
	if im.tts == nil {
		return ErrVoiceOff
	}
	res, err := im.store.Writer().ExecContext(ctx, `
		update web_imports set voiced = ?
		where source_book_id in (select id from source_books where book_id = ?)`, on, bookID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if on {
		if err := im.queueVoice(ctx, bookID); err != nil {
			return err
		}
	}
	im.events.Publish(events.Imports)
	im.poke()
	return nil
}

func (im *Importer) VoiceChapter(ctx context.Context, bookID string, index int) error {
	if im.tts == nil {
		return ErrVoiceOff
	}
	if im.library.BookVoice(bookID) == "" {
		return ErrNoBookVoice
	}
	p, _, err := im.openPublishing(ctx, bookID)
	if err != nil {
		return err
	}
	done := false
	for _, ch := range p.job.State().Chapters {
		done = done || ch.Index == index && ch.Done
	}
	if !done {
		return ErrNotTranslated
	}
	if err := im.library.Want(bookID, index); err != nil {
		return err
	}
	if err := im.queueVoice(ctx, bookID); err != nil {
		return err
	}
	im.voice.mu.Lock()
	im.voice.failedAt = time.Time{}
	delete(im.voice.failed, bookID)
	im.voice.mu.Unlock()
	im.events.Publish(events.Imports)
	im.poke()
	return nil
}

func (im *Importer) voiceTodo(ctx context.Context) (tasks []voiceTask, stuck bool) {
	if im.tts == nil {
		return nil, false
	}
	im.voice.mu.Lock()
	failedLately := time.Since(im.voice.failedAt) < voiceRetry
	im.voice.mu.Unlock()
	if failedLately {
		return nil, true
	}
	wanted := im.library.Wanted()
	rows, err := im.store.Reader().QueryContext(ctx, `
		select sb.book_id, w.voiced, w.voice_priority from web_imports w join source_books sb on sb.id = w.source_book_id
		where sb.book_id is not null`)
	if err != nil {
		slog.Error("listing books to voice", "err", err)
		return nil, true
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var book string
		var voiced bool
		var key int
		if rows.Scan(&book, &voiced, &key) != nil || !voiced && len(wanted[book]) == 0 || im.library.BookVoice(book) == "" {
			continue
		}
		tasks = append(tasks, voiceTask{book: book, asked: wanted[book], key: key})
	}
	return tasks, false
}

type voiceTask struct {
	book  string
	asked []int
	key   int
}

func (im *Importer) voiceTasks(ctx context.Context, tasks []voiceTask) (progressed, stuck bool) {
	for _, tk := range tasks {
		bookID := tk.book
		voiceID := im.library.BookVoice(bookID)
		if voiceID == "" {
			continue
		}
		did, err := im.voiceNext(ctx, bookID, voiceID, tk.asked)
		if err != nil {
			slog.Warn("voicing a chapter", "book", bookID, "err", err)
			im.voice.mu.Lock()
			im.voice.failedAt = time.Now()
			im.voice.failed[bookID] = err.Error()
			im.voice.mu.Unlock()
			im.events.Publish(events.Imports)
			return false, true
		}
		if did {
			return true, false
		}
	}
	return false, false
}

func (im *Importer) voiceNext(ctx context.Context, bookID, voiceID string, asked []int) (bool, error) {
	p, _, err := im.openPublishing(ctx, bookID)
	if err != nil {
		return false, err
	}
	var todo []int
	translated, voicedCount := 0, 0
	for _, ch := range p.job.State().Chapters {
		_, voiced := im.library.ChapterAudio(bookID, ch.Index)
		if ch.Done {
			translated++
			if voiced {
				voicedCount++
			}
		}
		if asked != nil && slices.Contains(asked, ch.Index) && voiced {
			im.library.Unwant(bookID, ch.Index)
		}
		if ch.Done && !voiced && (asked == nil || slices.Contains(asked, ch.Index)) {
			todo = append(todo, ch.Index)
		}
	}
	if len(todo) == 0 {
		return false, nil
	}
	im.translating.Lock()
	defer im.translating.Unlock()
	var title string
	_ = im.store.Reader().QueryRowContext(ctx, `select title from source_books where book_id = ?`, bookID).Scan(&title)
	im.voice.mu.Lock()
	im.voice.now = &VoiceProgress{BookID: bookID, Title: title, Chapter: todo[0], Voiced: voicedCount,
		Chapters: translated, Since: time.Now(), PerChapter: im.voice.took[bookID]}
	im.voice.mu.Unlock()
	defer func() {
		im.voice.mu.Lock()
		im.voice.now = nil
		im.voice.mu.Unlock()
		im.events.Publish(events.Imports)
	}()
	var unmarked []int
	for _, index := range todo[:min(markupAhead, len(todo))] {
		if _, err := os.Stat(im.library.ChapterBase(bookID, index) + ".json"); err != nil {
			unmarked = append(unmarked, index)
		}
	}
	for i, index := range unmarked {
		im.setVoicing(func(v *VoiceProgress) {
			v.Phase, v.Chapter, v.Part, v.Parts, v.Since = "markup", index, i+1, len(unmarked), time.Now()
		})
		if err := im.markChapter(ctx, p, bookID, index); err != nil {
			return false, err
		}
	}
	index := todo[0]
	raw, err := os.ReadFile(im.library.ChapterBase(bookID, index) + ".json")
	if err != nil {
		return false, err
	}
	var segs []audiobook.Segment
	if err := json.Unmarshal(raw, &segs); err != nil {
		return false, err
	}
	ref, refText, err := im.library.Reference(voiceID)
	if err != nil {
		return false, err
	}
	im.setVoicing(func(v *VoiceProgress) {
		v.Phase, v.Chapter, v.Part, v.Parts, v.Since = "voicing", index, 0, 0, time.Now()
	})
	defer func() {
		im.voice.mu.Lock()
		delete(im.voice.failed, bookID)
		im.voice.mu.Unlock()
		im.events.Publish(events.Imports)
	}()
	began := time.Now()
	wav, parts, err := im.tts.Chapter(ctx, segs, ref, refText, func(part, parts int) {
		im.setVoicing(func(v *VoiceProgress) { v.Part, v.Parts = part, parts })
	})
	if err != nil {
		return false, err
	}
	if err := im.library.SaveParts(bookID, index, parts); err != nil {
		return false, err
	}
	out, err := audiobook.Encode(ctx, wav, im.library.ChapterBase(bookID, index))
	if err != nil {
		return false, err
	}
	im.library.Unwant(bookID, index)
	if _, err := im.library.ChapterTrack(ctx, bookID, index); err != nil {
		slog.Warn("building a chapter's track", "book", bookID, "chapter", index, "err", err)
	}
	im.voice.mu.Lock()
	im.voice.took[bookID] = time.Since(began)
	im.voice.mu.Unlock()
	d, _ := audiobook.Duration(wav)
	slog.Info("voiced a chapter", "book", bookID, "chapter", index, "audio", d.Round(time.Second), "took", time.Since(began).Round(time.Second), "file", filepath.Base(out))
	return true, nil
}

func (im *Importer) markChapter(ctx context.Context, p *publishing, bookID string, index int) error {
	texts, err := p.texts(ctx, index, index)
	if err != nil {
		return err
	}
	if len(texts) == 0 {
		return fmt.Errorf("chapter %d has no text", index)
	}
	segs := audiobook.Mark(texts[0].Title, texts[0].Paragraphs)
	if spelled, err := audiobook.SpellNumbers(ctx, im.model, segs); err == nil {
		segs = spelled
	} else {
		slog.Warn("spelling numbers out", "book", bookID, "chapter", index, "err", err)
	}
	raw, err := json.Marshal(segs)
	if err != nil {
		return err
	}
	base := im.library.ChapterBase(bookID, index)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return err
	}
	return os.WriteFile(base+".json", raw, 0o644)
}

type VoiceQueued struct {
	BookID   string
	Title    string
	Asked    string
	Left     int
	Priority int
}

func (im *Importer) VoiceQueue(ctx context.Context) ([]VoiceQueued, error) {
	if im.tts == nil {
		return nil, nil
	}
	wanted := im.library.Wanted()
	rows, err := im.store.Reader().QueryContext(ctx, `
		select sb.book_id, sb.title, w.voiced, w.voice_priority from web_imports w join source_books sb on sb.id = w.source_book_id
		where sb.book_id is not null order by w.priority`)
	if err != nil {
		return nil, err
	}
	type book struct {
		id, title string
		voiced    bool
		priority  int
	}
	var books []book
	for rows.Next() {
		var b book
		if rows.Scan(&b.id, &b.title, &b.voiced, &b.priority) == nil && (b.voiced || len(wanted[b.id]) > 0) {
			books = append(books, b)
		}
	}
	_ = rows.Close()
	var out []VoiceQueued
	for _, b := range books {
		if im.library.BookVoice(b.id) == "" {
			continue
		}
		q := VoiceQueued{BookID: b.id, Title: b.title, Priority: b.priority}
		asked := slices.Sorted(slices.Values(wanted[b.id]))
		for i, n := range asked {
			if i > 0 {
				q.Asked += ", "
			}
			q.Asked += strconv.Itoa(n)
		}
		if b.voiced {
			p, _, err := im.openPublishing(ctx, b.id)
			if err != nil {
				return nil, err
			}
			for _, ch := range p.job.State().Chapters {
				if _, voiced := im.library.ChapterAudio(b.id, ch.Index); ch.Done && !voiced {
					q.Left++
				}
			}
		}
		if q.Left > 0 || q.Asked != "" {
			out = append(out, q)
		}
	}
	return out, nil
}

package webimport

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fess932/novelkit/novel"
	"github.com/fess932/ntranslate/llm"
	"github.com/fess932/ntranslate/source"
	"github.com/fess932/ntranslate/translate"

	"github.com/fess932/kobibri/internal/events"
	"github.com/fess932/kobibri/internal/store"
)

var ErrTranslatorDown = errors.New("the translation model is not reachable")

const (
	translatorRetry = time.Minute
)

type translatorState struct {
	mu         sync.Mutex
	perChapter time.Duration
	down       bool
	reason     string
	since      time.Time
	progress   map[int64]source.Progress
	events     *events.Bus
}

func (s *translatorState) set(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		if s.down {
			slog.Info("translation model is reachable again", "after", time.Since(s.since).Round(time.Second))
		}
		if s.down {
			s.events.Publish(events.Imports)
		}
		s.down, s.reason = false, ""
		return
	}
	if !s.down {
		s.since = time.Now()
		slog.Warn("translation model is not reachable; retrying every minute", "err", err)
	}
	if !s.down || s.reason != err.Error() {
		s.events.Publish(events.Imports)
	}
	s.down, s.reason = true, err.Error()
}

func (s *translatorState) record(sourceBookID int64, p source.Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.progress == nil {
		s.progress = map[int64]source.Progress{}
	}
	if s.progress[sourceBookID] != p {
		s.events.Publish(events.Imports)
	}
	s.progress[sourceBookID] = p
}

type TranslatorStatus struct {
	Enabled bool
	URL     string
	Active  string
	Model   string
	Down    bool
	Reason  string
	Since   time.Time
	Waiting int
}

func (im *Importer) Translator() TranslatorStatus {
	if im.translated == nil {
		return TranslatorStatus{}
	}
	s := &im.translator
	s.mu.Lock()
	defer s.mu.Unlock()
	waiting := 0
	for _, p := range s.progress {
		if p.Next != 0 {
			waiting++
		}
	}
	return TranslatorStatus{
		Enabled: true, URL: strings.Join(im.model.URLs(), ", "), Active: im.model.Active(), Model: im.model.Model(),
		Down: s.down, Reason: s.reason, Since: s.since, Waiting: waiting,
	}
}

func (im *Importer) TranslationProgress(sourceBookID int64) (source.Progress, bool) {
	s := &im.translator
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.progress[sourceBookID]
	return p, ok
}

func (im *Importer) Close() error {
	if im.foreign == nil {
		return nil
	}
	return im.foreign.Close()
}

func (im *Importer) poke() {
	select {
	case im.wake <- struct{}{}:
	default:
	}
}

func (im *Importer) translateNext(ctx context.Context, src novel.Source, remoteID string, opts ImportOptions) (*novel.ChapterInfo, error) {
	ts, ok := src.(*source.Translated)
	if !ok {
		return nil, nil
	}
	im.translating.Lock()
	defer im.translating.Unlock()
	p, err := ts.Progress(ctx, remoteID, opts.EditionID, opts.FromChapter, opts.ToChapter)
	if err != nil {
		return nil, err
	}
	if p.Next == 0 {
		return nil, nil
	}
	again := p.Queued > 0
	per := im.translator.average()
	im.runner.update(opts.statusKey, func(st *Status) {
		st.Phase, st.PhaseSince = "model", time.Now()
		st.Chapter, st.Chapters, st.Translated = p.Next, p.Total, p.Translated
		st.Again = p.Queued
		st.PerChapter = per
	})
	began := time.Now()
	im.stepMu.Lock()
	im.stepKey, im.stepBook = opts.statusKey, remoteID
	im.stepMu.Unlock()
	defer func() {
		im.stepMu.Lock()
		im.stepKey, im.stepBook = "", ""
		im.stepMu.Unlock()
	}()
	if err := im.model.Ping(ctx); err != nil {
		im.translator.set(err)
		if p.Translated == 0 {
			return nil, fmt.Errorf("%w (%s): %v", ErrTranslatorDown, strings.Join(im.model.URLs(), ", "), err)
		}
		return nil, nil
	}
	ci, err := ts.Next(ctx, remoteID, opts.EditionID, opts.FromChapter, opts.ToChapter)
	switch {
	case errors.Is(err, llm.ErrUnavailable):
		im.translator.set(err)
	case err == nil:
		im.translator.set(nil)
	}
	if err != nil {
		if p.Translated == 0 {
			return nil, err
		}
		slog.Warn("translating a chapter", "book", remoteID, "err", err)
		return nil, nil
	}
	if ci == nil {
		return nil, nil
	}
	per = im.translator.took(time.Since(began))
	if again {
		im.runner.update(opts.statusKey, func(st *Status) { st.PerChapter, st.Again = per, p.Queued-1 })
		slog.Info("translated a chapter again", "book", remoteID, "chapter", ci.Index, "queued", p.Queued-1)
		return ci, nil
	}
	im.runner.update(opts.statusKey, func(st *Status) {
		st.Translated, st.PerChapter = p.Translated+1, per
	})
	slog.Info("translated a chapter", "book", remoteID, "chapter", ci.Index, "translated", p.Translated+1, "of", p.Total)
	return nil, nil
}

func (im *Importer) RunTranslation(ctx context.Context) {
	if im.translated == nil {
		return
	}
	for {
		progressed, stuck := im.translateRound(ctx)
		if ctx.Err() == nil {
			if asked, _ := im.voiceRound(ctx, true); asked {
				progressed = true
			}
		}
		if !progressed && ctx.Err() == nil {
			voiced, voiceStuck := im.voiceRound(ctx, false)
			progressed, stuck = voiced, stuck || voiceStuck
		}
		if progressed {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		var retry <-chan time.Time
		if stuck || im.Translator().Down {
			retry = time.After(translatorRetry)
		}
		select {
		case <-ctx.Done():
			return
		case <-retry:
		case <-im.wake:
		}
	}
}

const pendingKey = "webimport:pending_translations"

type pendingImport struct {
	URL       string `json:"url"`
	EditionID string `json:"edition"`
	From      int    `json:"from"`
	To        int    `json:"to"`
}

func (im *Importer) pending(ctx context.Context) []pendingImport {
	raw, err := store.GetKV(ctx, im.store.Reader(), pendingKey)
	var out []pendingImport
	if err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (im *Importer) setPending(ctx context.Context, list []pendingImport) {
	defer im.events.Publish(events.Imports)
	raw, _ := json.Marshal(list)
	if err := store.SetKV(ctx, im.store.Writer(), pendingKey, string(raw)); err != nil {
		slog.Warn("remembering an import waiting for the translator", "err", err)
	}
}

func (im *Importer) addPending(ctx context.Context, rawURL string, opts ImportOptions) {
	list := im.pending(ctx)
	for _, p := range list {
		if p.URL == rawURL && p.EditionID == opts.EditionID {
			return
		}
	}
	im.setPending(ctx, append(list, pendingImport{rawURL, opts.EditionID, opts.FromChapter, opts.ToChapter}))
}

func (im *Importer) PendingTranslations(ctx context.Context) []string {
	var out []string
	for _, p := range im.pending(ctx) {
		out = append(out, p.URL)
	}
	return out
}

func (im *Importer) startPending(ctx context.Context) bool {
	list := im.pending(ctx)
	if len(list) == 0 {
		return false
	}
	var left []pendingImport
	started := false
	for _, p := range list {
		_, err := im.run(ctx, p.URL, ImportOptions{EditionID: p.EditionID, FromChapter: p.From, ToChapter: p.To})
		switch {
		case err == nil:
			started = true
		case errors.Is(err, ErrTranslatorDown), errors.Is(err, errAlreadyRunning):
			left = append(left, p)
		default:
			slog.Warn("an import waiting for the translator failed", "url", p.URL, "err", err)
		}
	}
	im.setPending(ctx, left)
	return started
}

func (im *Importer) translateRound(ctx context.Context) (progressed, stuck bool) {
	if im.startPending(ctx) {
		return true, false
	}
	imports, err := im.List(ctx)
	if err != nil {
		slog.Error("listing imported books", "err", err)
		return false, true
	}
	byPriority(imports)
	pending := len(im.pending(ctx)) > 0
	type work struct {
		it       Imported
		remoteID string
		p        source.Progress
	}
	var todo []work
	for _, it := range imports {
		if ctx.Err() != nil {
			return false, false
		}
		if it.Provider != im.translated.ID() || it.Paused {
			continue
		}
		remoteID, ok := im.translated.ParseRef(it.URL)
		if !ok {
			continue
		}
		p, err := im.translated.Progress(ctx, remoteID, it.EditionID, it.FromChapter, it.ToChapter)
		if err != nil {
			slog.Warn("translation progress", "url", it.URL, "err", err)
			stuck = true
			continue
		}
		im.translator.record(it.SourceBookID, p)
		if p.Next != 0 {
			todo = append(todo, work{it, remoteID, p})
		}
	}
	for _, w := range todo {
		it, remoteID, p := w.it, w.remoteID, w.p
		pending = true
		if err := im.model.Ping(ctx); err != nil {
			im.translator.set(err)
			return false, true
		}
		res, err := im.run(ctx, it.URL, ImportOptions{
			EditionID: it.EditionID, FromChapter: it.FromChapter, ToChapter: it.ToChapter,
		})
		switch {
		case errors.Is(err, errAlreadyRunning):
			continue
		case err != nil:
			slog.Warn("translating", "url", it.URL, "err", err)
			stuck = true
			continue
		}
		if p2, err := im.translated.Progress(ctx, remoteID, it.EditionID, it.FromChapter, it.ToChapter); err == nil {
			im.translator.record(it.SourceBookID, p2)
			if p2.Translated > p.Translated || p2.Next != p.Next || res.Added > 0 {
				return true, false
			}
		}
		stuck = true
	}
	if !pending {
		im.translator.set(nil)
	}
	return false, stuck
}

func (im *Importer) logTranslator(format string, args ...any) {
	im.stepMu.Lock()
	k, book := im.stepKey, im.stepBook
	im.stepMu.Unlock()
	slog.Info("translator: "+fmt.Sprintf(format, args...), "book", book, "chapter", im.runner.peek(k).Chapter)
}

func (im *Importer) onStep(s translate.Step) {
	im.stepMu.Lock()
	k := im.stepKey
	im.stepMu.Unlock()
	im.runner.update(k, func(st *Status) {
		st.Phase, st.PhaseSince = string(s.Stage), time.Now()
		st.Piece, st.Pieces, st.Attempt = s.Piece, s.Pieces, s.Attempt
	})
}

func (s *translatorState) took(d time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.perChapter == 0 {
		s.perChapter = d
	} else {
		s.perChapter = (s.perChapter*3 + d) / 4
	}
	return s.perChapter
}

func (s *translatorState) average() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.perChapter
}

func byPriority(imports []Imported) {
	slices.SortStableFunc(imports, func(a, b Imported) int { return cmp.Compare(a.Priority, b.Priority) })
}

func (im *Importer) TranslationQueue(ctx context.Context) ([]Imported, error) {
	if im.translated == nil {
		return nil, nil
	}
	imports, err := im.List(ctx)
	if err != nil {
		return nil, err
	}
	byPriority(imports)
	var queue []Imported
	for _, it := range imports {
		if it.Provider == im.translated.ID() && it.Translation != nil && (it.Translation.Next != 0 || it.Translation.Queued > 0) {
			queue = append(queue, it)
		}
	}
	return queue, nil
}

func (im *Importer) MoveTranslation(ctx context.Context, bookID string, up bool) error {
	queue, err := im.TranslationQueue(ctx)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(queue, func(it Imported) bool { return it.BookID == bookID })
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
	defer im.events.Publish(events.Imports)
	return im.store.Tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `select source_book_id from web_imports order by priority, source_book_id`)
		if err != nil {
			return err
		}
		var order []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			order = append(order, id)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		a, b := slices.Index(order, queue[at].SourceBookID), slices.Index(order, queue[other].SourceBookID)
		if a < 0 || b < 0 {
			return ErrNotImported
		}
		order[a], order[b] = order[b], order[a]
		for n, id := range order {
			if _, err := tx.ExecContext(ctx, `update web_imports set priority = ? where source_book_id = ?`, n+1, id); err != nil {
				return err
			}
		}
		return nil
	})
}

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

func (im *Importer) saveProgress(ctx context.Context, sourceBookID int64, p source.Progress) {
	res, err := im.store.Writer().ExecContext(ctx, `
		update web_imports
		set translation_total = ?, translation_done = ?, translation_next = ?, translation_queued = ?
		where source_book_id = ?
		  and (translation_total is null or translation_total != ? or translation_done != ?
		       or translation_next != ? or translation_queued != ?)`,
		p.Total, p.Translated, p.Next, p.Queued, sourceBookID,
		p.Total, p.Translated, p.Next, p.Queued)
	if err != nil {
		slog.Warn("saving translation progress", "source_book", sourceBookID, "err", err)
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		im.events.Publish(events.Imports)
	}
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
	if len(im.translated) == 0 {
		return TranslatorStatus{}
	}
	waiting := 0
	_ = im.store.Reader().QueryRowContext(context.Background(),
		`select count(*) from web_imports where translation_next != 0`).Scan(&waiting)
	s := &im.translator
	s.mu.Lock()
	defer s.mu.Unlock()
	return TranslatorStatus{
		Enabled: true, URL: strings.Join(im.model.URLs(), ", "), Active: im.model.Active(), Model: im.model.Model(),
		Down: s.down, Reason: s.reason, Since: s.since, Waiting: waiting,
	}
}

func (im *Importer) TranslationProgress(ctx context.Context, sourceBookID int64) (source.Progress, bool) {
	var total sql.NullInt64
	var p source.Progress
	err := im.store.Reader().QueryRowContext(ctx, `
		select translation_total, translation_done, translation_next, translation_queued
		from web_imports where source_book_id = ?`, sourceBookID).
		Scan(&total, &p.Translated, &p.Next, &p.Queued)
	if err != nil || !total.Valid {
		return source.Progress{}, false
	}
	p.Total = int(total.Int64)
	return p, true
}

func (im *Importer) Close() error {
	var errs []error
	for _, c := range im.closers {
		errs = append(errs, c.Close())
	}
	return errors.Join(errs...)
}

func (im *Importer) poke() {
	select {
	case im.wake <- struct{}{}:
	default:
	}
}

func (im *Importer) recordProgress(ctx context.Context, src novel.Source, remoteID string, sourceBookID int64, opts ImportOptions) {
	ts, ok := src.(*source.Translated)
	if !ok {
		return
	}
	if p, err := ts.Progress(ctx, remoteID, opts.EditionID, opts.FromChapter, opts.ToChapter); err == nil {
		im.saveProgress(ctx, sourceBookID, p)
	}
}

func (im *Importer) prepareBook(ctx context.Context, ts *source.Translated, remoteID string, opts ImportOptions) error {
	im.runner.update(opts.statusKey, func(st *Status) { st.Waiting = true })
	im.translating.Lock()
	defer im.translating.Unlock()
	im.runner.update(opts.statusKey, func(st *Status) {
		st.Waiting, st.Phase, st.PhaseSince = false, "model", time.Now()
	})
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
		return fmt.Errorf("%w (%s): %v", ErrTranslatorDown, strings.Join(im.model.URLs(), ", "), err)
	}
	if err := ts.Prepare(ctx, remoteID); err != nil {
		if errors.Is(err, llm.ErrUnavailable) {
			im.translator.set(err)
			return fmt.Errorf("%w: %v", ErrTranslatorDown, err)
		}
		return fmt.Errorf("translate the title and description: %w", err)
	}
	im.translator.set(nil)
	return nil
}

func (im *Importer) translateNext(ctx context.Context, src novel.Source, remoteID string, opts ImportOptions) (*novel.ChapterInfo, error) {
	ts, ok := src.(*source.Translated)
	if !ok {
		return nil, nil
	}
	im.runner.update(opts.statusKey, func(st *Status) { st.Waiting = true })
	im.translating.Lock()
	defer im.translating.Unlock()
	im.runner.update(opts.statusKey, func(st *Status) { st.Waiting = false })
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
	if len(im.translated) == 0 {
		return
	}
	for {
		progressed, stuck := im.translateRound(ctx)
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
	return im.importList(ctx, pendingKey)
}

func (im *Importer) setPending(ctx context.Context, list []pendingImport) {
	defer im.events.Publish(events.Imports)
	im.setImportList(ctx, pendingKey, list)
}

func (im *Importer) importList(ctx context.Context, key string) []pendingImport {
	raw, err := store.GetKV(ctx, im.store.Reader(), key)
	var out []pendingImport
	if err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (im *Importer) setImportList(ctx context.Context, key string, list []pendingImport) {
	raw, _ := json.Marshal(list)
	if err := store.SetKV(ctx, im.store.Writer(), key, string(raw)); err != nil {
		slog.Warn("remembering an import", "key", key, "err", err)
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
		ts       *source.Translated
		remoteID string
		p        source.Progress
	}
	var todo []work
	for _, it := range imports {
		if ctx.Err() != nil {
			return false, false
		}
		ts := im.translated[it.Provider]
		if ts == nil || it.Paused {
			continue
		}
		remoteID, ok := ts.ParseRef(it.URL)
		if !ok {
			continue
		}
		p, err := ts.Progress(ctx, remoteID, it.EditionID, it.FromChapter, it.ToChapter)
		if err != nil {
			slog.Warn("translation progress", "url", it.URL, "err", err)
			stuck = true
			continue
		}
		im.saveProgress(ctx, it.SourceBookID, p)
		if p.Next != 0 {
			todo = append(todo, work{it, ts, remoteID, p})
		}
	}
	voice, voiceStuck := im.voiceTodo(ctx)
	stuck = stuck || voiceStuck
	type entry struct {
		key   int
		work  *work
		voice *voiceTask
	}
	var queue []entry
	for i := range todo {
		queue = append(queue, entry{key: todo[i].it.Priority, work: &todo[i]})
	}
	for i := range voice {
		queue = append(queue, entry{key: voice[i].key, voice: &voice[i]})
	}
	slices.SortStableFunc(queue, func(a, b entry) int { return cmp.Compare(queueKey(a.key), queueKey(b.key)) })
	for _, e := range queue {
		if ctx.Err() != nil {
			return false, false
		}
		if e.voice != nil {
			did, voiceStuck := im.voiceTasks(ctx, []voiceTask{*e.voice})
			if did {
				return true, false
			}
			stuck = stuck || voiceStuck
			continue
		}
		w := *e.work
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
		if p2, err := w.ts.Progress(ctx, remoteID, it.EditionID, it.FromChapter, it.ToChapter); err == nil {
			im.saveProgress(ctx, it.SourceBookID, p2)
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
	if len(im.translated) == 0 {
		return nil, nil
	}
	imports, err := im.List(ctx)
	if err != nil {
		return nil, err
	}
	byPriority(imports)
	var queue []Imported
	for _, it := range imports {
		if im.translated[it.Provider] != nil && !it.Paused && it.Translation != nil && (it.Translation.Next != 0 || it.Translation.Queued > 0) {
			queue = append(queue, it)
		}
	}
	return queue, nil
}

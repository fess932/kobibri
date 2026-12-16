package webimport

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fess932/novelkit/job"

	"github.com/fess932/kobibri/internal/events"
	"github.com/fess932/kobibri/internal/store"
)

// Status is an import that is running, or has just finished.
type Status struct {
	URL       string
	EditionID string
	Title     string
	Done      int
	Total     int
	ETA       time.Duration
	StartedAt time.Time
	Err       string
	Finished  bool

	ErrKind string

	Phase      string
	PhaseSince time.Time
	PerChapter time.Duration
	Chapter    int
	Chapters   int
	Translated int
	Again      int
	Piece      int
	Pieces     int
	Attempt    int

	Pausing     bool
	Waiting     bool
	Translating bool
}

func (s Status) PhaseFor() time.Duration { return time.Since(s.PhaseSince) }

func (s Status) Left() int { return s.Chapters - s.Translated }

func (s Status) TranslatedPercent() int {
	if s.Chapters <= 0 {
		return 0
	}
	return s.Translated * 100 / s.Chapters
}

// Percent is how far along the download is.
func (s Status) Percent() int {
	if s.Total <= 0 {
		return 0
	}
	return s.Done * 100 / s.Total
}

// runner keeps one import per book at a time.
//
// Without it, a periodic check and someone pressing the button could download
// the same book twice at once, into the same cache directory and over the same
// assembled file.
type runner struct {
	mu      sync.Mutex
	running map[string]*Status
	events  *events.Bus
}

func newRunner() *runner { return &runner{running: map[string]*Status{}} }

func (r *runner) notify() { r.events.Publish(events.Imports) }

func key(url, editionID string) string { return url + "#" + editionID }

// acquire claims a book. It returns false when that book is already being
// downloaded.
func (r *runner) acquire(url, editionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	k := key(url, editionID)
	if st, ok := r.running[k]; ok && !st.Finished {
		return false
	}
	r.running[k] = &Status{URL: url, EditionID: editionID, StartedAt: time.Now()}
	r.notify()
	return true
}

func (r *runner) progress(url, editionID string, e job.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.running[key(url, editionID)]; st != nil {
		st.Done, st.Total, st.ETA = e.Progress.Done, e.Progress.Total, e.ETA
		r.notify()
	}
}

func (r *runner) peek(k string) Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.running[k]; st != nil {
		return *st
	}
	return Status{}
}

func (r *runner) update(k string, fn func(*Status)) {
	if k == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.running[k]; st != nil && !st.Finished {
		fn(st)
		r.notify()
	}
}

func (r *runner) finish(url, editionID string, res Result, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	st := r.running[key(url, editionID)]
	if st == nil {
		return
	}
	st.Finished = true
	defer r.notify()
	if err != nil {
		st.Err = err.Error()
		st.ErrKind = errorKind(err)
		return
	}
	st.Title = res.Title
	st.Done, st.Total = res.Chapters, res.Chapters
}

// snapshot returns what to show, forgetting quiet successes after a while.
func (r *runner) snapshot() []Status {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]Status, 0, len(r.running))
	for k, st := range r.running {
		// A finished import stays visible for a minute so whoever started it
		// sees how it went; a failed one stays until it is tried again.
		if st.Finished && st.Err == "" && time.Since(st.StartedAt) > time.Minute {
			delete(r.running, k)
			defer r.notify()
			continue
		}
		out = append(out, *st)
	}
	return out
}

func (r *runner) busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, st := range r.running {
		if !st.Finished {
			return true
		}
	}
	return false
}

// run performs one import under the guard, reporting progress as it goes.
func (im *Importer) run(ctx context.Context, rawURL string, opts ImportOptions) (Result, error) {
	if !im.runner.acquire(rawURL, opts.EditionID) {
		return Result{}, errAlreadyRunning
	}

	opts.onProgress = func(e job.Event) { im.runner.progress(rawURL, opts.EditionID, e) }
	opts.statusKey = key(rawURL, opts.EditionID)

	res, err := im.Import(ctx, rawURL, opts)
	im.runner.finish(rawURL, opts.EditionID, res, err)
	if err == nil {
		im.poke()
	}
	return res, err
}

var errAlreadyRunning = errors.New("that book is already downloading")

var errFixedRange = errors.New("that book was imported with a last chapter set and is not checked again")

// Start begins an import in the background and says whether it started one.
//
// The context is deliberately not a request's: a browser navigating away must
// not abandon a download half done.
func (im *Importer) Start(ctx context.Context, rawURL string, opts ImportOptions) bool {
	existing, err := im.existingImport(ctx, rawURL, opts.EditionID)
	if err == nil && existing != nil && !existing.covers(opts) {
		if err := im.setRange(ctx, existing.SourceBookID, opts.FromChapter, opts.ToChapter); err != nil {
			slog.Warn("keeping the chapter range", "url", rawURL, "err", err)
		}
	}
	if !im.runner.acquire(rawURL, opts.EditionID) {
		return false
	}
	if err == nil && existing == nil {
		im.markStarted(ctx, rawURL, opts, true)
	}

	go func() {
		opts.onProgress = func(e job.Event) { im.runner.progress(rawURL, opts.EditionID, e) }
		opts.statusKey = key(rawURL, opts.EditionID)

		res, err := im.Import(ctx, rawURL, opts)
		im.runner.finish(rawURL, opts.EditionID, res, err)
		if ctx.Err() == nil {
			im.markStarted(ctx, rawURL, opts, false)
		}
		if errors.Is(err, ErrTranslatorDown) {
			im.addPending(ctx, rawURL, opts)
			slog.Warn("import waits for the translator", "url", rawURL, "err", err)
			return
		}
		if err != nil {
			slog.Error("import failed", "url", rawURL, "err", err)
			return
		}
		im.poke()
		slog.Info("imported a book", "url", rawURL, "title", res.Title, "chapters", res.Chapters)
	}()
	return true
}

func (im *Importer) setRange(ctx context.Context, sourceBookID int64, from, to int) error {
	_, err := im.store.Writer().ExecContext(ctx,
		`update web_imports set from_chapter = ?, to_chapter = ? where source_book_id = ?`, from, to, sourceBookID)
	return err
}

const startedKey = "webimport:started"

func (im *Importer) markStarted(ctx context.Context, rawURL string, opts ImportOptions, on bool) {
	im.startedMu.Lock()
	defer im.startedMu.Unlock()
	var list []pendingImport
	for _, p := range im.importList(ctx, startedKey) {
		if p.URL != rawURL || p.EditionID != opts.EditionID {
			list = append(list, p)
		}
	}
	if on {
		list = append(list, pendingImport{rawURL, opts.EditionID, opts.FromChapter, opts.ToChapter})
	}
	im.setImportList(ctx, startedKey, list)
}

func (im *Importer) ResumeStarted(ctx context.Context) {
	for _, p := range im.importList(ctx, startedKey) {
		slog.Info("resuming an import cut short by a restart", "url", p.URL)
		im.Start(ctx, p.URL, ImportOptions{EditionID: p.EditionID, FromChapter: p.From, ToChapter: p.To})
	}
}

// StartRefresh checks one imported book for new chapters, in the background.
func (im *Importer) StartRefresh(ctx context.Context, bookID string) error {
	url, opts, err := im.linkOf(ctx, bookID)
	if err != nil {
		return err
	}
	if opts.ToChapter > 0 {
		return errFixedRange
	}
	if !im.Start(ctx, url, opts) {
		return errAlreadyRunning
	}
	return nil
}

func (im *Importer) StartRedownload(ctx context.Context, bookID string) error {
	url, opts, err := im.linkOf(ctx, bookID)
	if err != nil {
		return err
	}
	opts.Redownload = true
	if !im.Start(ctx, url, opts) {
		return errAlreadyRunning
	}
	return nil
}

func (im *Importer) StartRange(ctx context.Context, bookID string, from, to int) error {
	url, opts, err := im.linkOf(ctx, bookID)
	if err != nil {
		return err
	}
	existing, err := im.existingImport(ctx, url, opts.EditionID)
	if err != nil {
		return err
	}
	if existing == nil {
		return ErrNotImported
	}
	if err := im.setRange(ctx, existing.SourceBookID, from, to); err != nil {
		return err
	}
	opts.FromChapter, opts.ToChapter, opts.Rebuild, opts.noTranslation = from, to, true, true
	if src, remoteID, err := im.resolve(url); err == nil {
		im.recordProgress(ctx, src, remoteID, existing.SourceBookID, opts)
	}
	im.events.Publish(events.Imports)
	im.Start(ctx, url, opts)
	im.poke()
	return nil
}

func (im *Importer) StartRebuild(ctx context.Context, bookID string) error {
	url, opts, err := im.linkOf(ctx, bookID)
	if err != nil {
		return err
	}
	opts.Rebuild = true
	if !im.Start(ctx, url, opts) {
		return errAlreadyRunning
	}
	return nil
}

// Running returns what to show on the page.
func (im *Importer) Running() []Status { return im.runner.snapshot() }

// Busy reports whether anything is downloading, so a page can decide whether it
// is worth refreshing itself.
func (im *Importer) Busy() bool { return im.runner.busy() }

// RefreshAll checks every imported book for newly published chapters: one book
// at a time on each site, since these are other people's sites, and the sites
// side by side, so one slow site does not hold the others up.
func (im *Importer) RefreshAll(ctx context.Context) {
	imports, err := im.List(ctx)
	if err != nil {
		slog.Error("listing imported books", "err", err)
		return
	}

	bySite := map[string][]Imported{}
	for _, it := range imports {
		if it.ToChapter > 0 || it.Paused {
			continue
		}
		site := it.URL
		if u, err := url.Parse(it.URL); err == nil {
			site = u.Host
		}
		bySite[site] = append(bySite[site], it)
	}

	var checked, updated atomic.Int32
	var wg sync.WaitGroup
	for _, books := range bySite {
		wg.Go(func() {
			for _, it := range books {
				if ctx.Err() != nil {
					return
				}
				res, err := im.run(ctx, it.URL, ImportOptions{
					EditionID: it.EditionID, FromChapter: it.FromChapter, ToChapter: it.ToChapter,
					noTranslation: true,
				})
				switch {
				case errors.Is(err, errAlreadyRunning):
					continue
				case err != nil:
					slog.Warn("checking for new chapters", "url", it.URL, "err", err)
					continue
				}
				checked.Add(1)
				if res.Rebuilt {
					updated.Add(1)
					slog.Info("book updated", "title", res.Title,
						"new_chapters", res.Added, "chapters", res.Chapters)
				}
			}
		})
	}
	wg.Wait()

	if checked.Load() > 0 {
		slog.Info("checked imported books for new chapters",
			"checked", checked.Load(), "updated", updated.Load())
	}
}

// lastRefreshKey remembers when the last sweep ran, so restarting the server does
// not start one.
const lastRefreshKey = "webimport:last_refresh"

// RunPeriodicRefresh checks for new chapters on a timer until the context ends.
//
// The last sweep is remembered in the database rather than only in memory. A
// server that is restarted often would otherwise hammer every site it knows on
// every start, which is both rude and a good way to get a token refused.
func (im *Importer) RunPeriodicRefresh(ctx context.Context, every time.Duration) {
	if every <= 0 {
		slog.Info("periodic checking for new chapters is switched off")
		return
	}

	// Not immediately on start even when one is due: a restart should not set
	// every site going at once, and nothing here is urgent.
	wait := time.Minute
	if due := im.nextRefreshIn(ctx, every); due > wait {
		wait = due
		slog.Info("next check for new chapters", "in", wait.Round(time.Minute))
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		im.RefreshAll(ctx)
		im.recordRefresh(ctx)
		timer.Reset(every)
	}
}

// nextRefreshIn is how long is left of the interval, or zero when one is due.
func (im *Importer) nextRefreshIn(ctx context.Context, every time.Duration) time.Duration {
	raw, err := store.GetKV(ctx, im.store.Reader(), lastRefreshKey)
	if err != nil || raw == "" {
		return 0
	}
	last := store.ParseTime(raw)
	if last.IsZero() {
		return 0
	}
	if left := every - time.Since(last); left > 0 {
		return left
	}
	return 0
}

func (im *Importer) recordRefresh(ctx context.Context) {
	if err := store.SetKV(ctx, im.store.Writer(), lastRefreshKey, store.Now()); err != nil {
		slog.Warn("recording the last check for new chapters", "err", err)
	}
}

func (im *Importer) linkOf(ctx context.Context, bookID string) (url string, opts ImportOptions, err error) {
	err = im.store.Reader().QueryRowContext(ctx, `
		select w.url, w.edition_id, w.from_chapter, w.to_chapter from web_imports w
		join source_books sb on sb.id = w.source_book_id
		where sb.book_id = ? limit 1`, bookID).
		Scan(&url, &opts.EditionID, &opts.FromChapter, &opts.ToChapter)
	return url, opts, err
}

func errorKind(err error) string {
	switch {
	case errors.Is(err, ErrTranslatorDown):
		return "translatorDown"
	case errors.Is(err, ErrSiteBlocked):
		return "siteBlocked"
	case errors.Is(err, ErrSiteSlow):
		return "siteSlow"
	case errors.Is(err, ErrNotFound):
		return "notFound"
	}
	return ""
}

func (s Status) Remaining() time.Duration {
	left := s.Chapters - s.Translated
	if s.PerChapter <= 0 || left <= 0 {
		return 0
	}
	return time.Duration(left) * s.PerChapter
}

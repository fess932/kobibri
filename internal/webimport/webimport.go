// Package webimport brings in books that are published on the web rather than
// sitting in a Calibre library.
//
// The imported book joins the library through exactly the same path as any
// other: a source row, an identity key, a canonical book. Only where the file
// came from differs, so merging, conversion and sync never learn about it.
package webimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fess932/novelkit/imagex"
	"github.com/fess932/novelkit/job"
	"github.com/fess932/novelkit/novel"
	"github.com/fess932/novelkit/sources/all"
	"github.com/fess932/ntranslate/llm"
	"github.com/fess932/ntranslate/source"
	"github.com/fess932/ntranslate/translate"

	"github.com/fess932/kobibri/internal/audiobook"
	"github.com/fess932/kobibri/internal/events"
	"github.com/fess932/kobibri/internal/ingest"
	"github.com/fess932/kobibri/internal/store"
)

// SourceKind marks a source whose books come from the web.
const SourceKind = "web"

var (
	// ErrUnsupported means no provider recognises the site.
	ErrUnsupported = errors.New("no provider handles that site")
	// ErrUnreadableLink means the site is one we support but the link itself
	// could not be read. Worth telling apart from the above: the answer is a
	// different link, not a different tool.
	ErrUnreadableLink = errors.New("that link could not be read")
	// ErrNotFound means the site says there is no such book. It is worth its own
	// error because the site answers exactly the same way for a title that is
	// only visible to a signed-in account, and an access token is the fix.
	ErrNotFound    = errors.New("the site has no such book, or it is only visible to a signed-in account")
	ErrSiteBlocked = errors.New("the site did not let the browser through its bot check")
	ErrSiteSlow    = errors.New("the site did not answer in time")
)

// resolve finds the provider for a link and extracts the book's slug from it.
//
// novelkit tells the two failures apart, and they are worth keeping apart here
// too: "we do not do that site" and "we do that site but cannot read that
// address" call for different things from the person holding the link.
func (im *Importer) resolve(rawURL string) (novel.Source, string, error) {
	src, id, err := im.providers().Resolve(rawURL)
	switch {
	case errors.Is(err, novel.ErrUnsupported):
		return nil, "", fmt.Errorf("%w: %s", ErrUnsupported, rawURL)
	case errors.Is(err, novel.ErrBadReference):
		return nil, "", fmt.Errorf("%w: %s recognises the site but found no book in this "+
			"address; try the link to the title's own page", ErrUnreadableLink, src.ID())
	case err != nil:
		return nil, "", err
	}
	return src, id, nil
}

// Importer downloads books from the web and files them in the library.
type Importer struct {
	store *store.Store
	// mu guards registry, which is replaced wholesale when the access token
	// changes rather than mutated under a running download.
	mu        sync.RWMutex
	registry  *novel.Registry
	token     tokenState
	jobs      *job.Store
	runner    *runner
	onRebuilt func()

	sources    []novel.Source
	closers    []io.Closer
	translated map[string]*source.Translated
	model      *llm.Pool
	translator translatorState
	stepMu     sync.Mutex
	stepKey    string
	stepBook   string
	// translating lets one chapter at a time reach the model.
	translating sync.Mutex
	startedMu   sync.Mutex
	events      *events.Bus
	wake        chan struct{}
	challenged  chan struct{}
	// booksDir is where the assembled EPUBs live. It doubles as the library
	// path of the web source, so the ordinary file resolution applies.
	booksDir string

	tts     *audiobook.TTS
	library *audiobook.Library
	voice   voicing
}

type Options struct {
	Store  *store.Store
	Events *events.Bus
	// Root holds both the download cache and the assembled books.
	Root string

	Browser        string
	TranslateURL   string
	TranslateModel string
	TTSURL         string
	TTSModel       string
}

func New(opts Options) (*Importer, error) {
	jobsDir := filepath.Join(opts.Root, "jobs")
	booksDir := filepath.Join(opts.Root, "books")
	for _, d := range []string{jobsDir, booksDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("create %s: %w", d, err)
		}
	}

	jobs, err := job.OpenStore(jobsDir)
	if err != nil {
		return nil, fmt.Errorf("open download cache: %w", err)
	}

	im := &Importer{
		store: opts.Store, jobs: jobs,
		booksDir: booksDir, runner: newRunner(),
		wake: make(chan struct{}, 1), challenged: make(chan struct{}, 1),
	}
	im.events = opts.Events
	im.runner.events = opts.Events
	im.translator.events = opts.Events
	var tr *translate.Translator
	if opts.TranslateURL != "" {
		im.model = llm.NewPool(llm.SplitURLs(opts.TranslateURL), opts.TranslateModel)
		tr = translate.New(im.model)
		tr.Progress = im.onStep
		tr.Log = im.logTranslator
		if opts.TTSURL != "" && opts.TTSModel != "" {
			im.tts = &audiobook.TTS{URL: strings.TrimSuffix(opts.TTSURL, "/"), Model: opts.TTSModel, Client: &http.Client{Timeout: 30 * time.Minute}}
		}
	}
	im.translated = map[string]*source.Translated{}
	for _, site := range all.New(all.Options{Browser: opts.Browser, Notify: im.browserNotice}) {
		if c, ok := site.Source.(io.Closer); ok {
			im.closers = append(im.closers, c)
		}
		if tr == nil || site.Language == source.Language {
			im.sources = append(im.sources, site.Source)
			continue
		}
		ts := source.Wrap(site.Source, filepath.Join(opts.Root, "translations"), tr)
		ts.Model = opts.TranslateModel
		im.translated[ts.ID()] = ts
		im.sources = append(im.sources, ts)
	}
	im.library = &audiobook.Library{Root: filepath.Join(opts.Root, "audio")}
	im.voice.making, im.voice.failed, im.voice.took = map[string]bool{}, map[string]string{}, map[string]time.Duration{}
	im.rebuildRegistry()
	// A token stored earlier has to be in place before the first lookup: without
	// it, a title that needs one answers 404 and looks like a bad link.
	im.loadToken(context.Background())
	return im, nil
}

func (im *Importer) OnRebuilt(fn func()) { im.onRebuilt = fn }

// BooksDir is the directory the web source's files live in.
func (im *Importer) BooksDir() string { return im.booksDir }

// Providers lists the sites that can be imported from.
func (im *Importer) Providers() []string {
	sources := im.providers().Sources()
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = s.ID()
	}
	return out
}

// Supports reports whether a link can be imported — both that the site is one
// we handle and that this particular address can be read.
func (im *Importer) Supports(rawURL string) bool {
	_, _, err := im.resolve(strings.TrimSpace(rawURL))
	return err == nil
}

// Result describes what an import produced.
type Result struct {
	BookID   string
	Title    string
	Chapters int
	Missing  int
	Size     int64
	// New is false when the link had already been imported and this run only
	// fetched newly published chapters.
	New bool
	// Added counts the chapters this run downloaded that were not there before.
	Added int
	// Rebuilt is false when the check found nothing and the assembled file was
	// left exactly as it was.
	Rebuilt bool
}

// Edition is one translation of a title. Sites that carry several are the norm
// rather than the exception, and they are genuinely different texts: different
// wording, and often different chapter numbering.
type Edition struct {
	ID       string
	Name     string
	Teams    []string
	Chapters int
}

// Editions lists the translations available for a link, so a person can choose
// before anything is downloaded.
func (im *Importer) Editions(ctx context.Context, rawURL string) ([]Edition, error) {
	src, remoteID, err := im.resolve(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, err
	}

	book, err := im.lookupBook(ctx, src, remoteID)
	if err != nil {
		return nil, im.explain(err)
	}

	out := make([]Edition, 0, len(book.Editions))
	for _, e := range book.Editions {
		out = append(out, Edition{ID: e.ID, Name: e.Name, Teams: e.Teams, Chapters: e.Chapters})
	}
	return out, nil
}

// explain turns a provider's failure into something worth reading.
//
// A 404 from the site means one of two things and looks identical either way:
// the book is not there, or it is there and hidden from anyone not signed in.
// Saying so is the difference between a person giving up and a person pasting
// in a token.
func (im *Importer) explain(err error) error {
	if !errors.Is(err, novel.ErrNotFound) {
		return err
	}
	if im.HasToken() {
		return fmt.Errorf("%w (an access token is set, so it may simply not be there)", ErrNotFound)
	}
	return ErrNotFound
}

// ImportOptions choose what to import.
type ImportOptions struct {
	// EditionID selects the translation. Empty takes whatever the site offers
	// by default, which is the only sensible choice when there is just one.
	EditionID string

	FromChapter int
	ToChapter   int

	Rebuild    bool
	Redownload bool

	// onProgress reports each chapter as it lands, for the interface to show.
	onProgress func(job.Event)
	statusKey  string
	// noTranslation leaves the chapters to the translation queue, which
	// takes the books in their priority order, one chapter at a time.
	noTranslation bool
}

// Import downloads a book and files it in the library. Called again with the
// same link and translation it fetches whatever has been published since.
func (im *Importer) Import(ctx context.Context, rawURL string, opts ImportOptions) (Result, error) {
	rawURL = strings.TrimSpace(rawURL)

	src, remoteID, err := im.resolve(rawURL)
	if err != nil {
		return Result{}, err
	}

	existing, err := im.existingImport(ctx, rawURL, opts.EditionID)
	if err != nil {
		return Result{}, err
	}

	paused := im.paused(ctx, rawURL, opts.EditionID)
	ts, translated := src.(*source.Translated)
	var again *novel.ChapterInfo
	switch {
	case paused || opts.noTranslation:
	case translated && existing == nil:
		err = im.prepareBook(ctx, ts, remoteID, opts)
	default:
		again, err = im.translateNext(ctx, src, remoteID, opts)
	}
	if err != nil {
		return Result{}, err
	}
	im.runner.update(opts.statusKey, func(st *Status) {
		if st.Phase != "" {
			st.Phase, st.PhaseSince, st.Piece, st.Pieces, st.Attempt = "build", time.Now(), 0, 0, 0
		}
	})

	sourceID, err := im.webSource(ctx)
	if err != nil {
		return Result{}, err
	}

	// Whether the book is already known is a question about our library; the
	// download cache is novelkit's business. Planning again is the right move
	// either way: the cache directory is derived from the book, so an existing
	// one is reused, already-downloaded chapters are kept, and any newly
	// published ones are added to the list.
	alreadyKnown := existing != nil

	if alreadyKnown {
		im.restoreCache(existing.JobDir)
	}
	redownload := opts.Redownload && alreadyKnown
	if redownload {
		if err := im.setCacheAside(existing.JobDir); err != nil {
			return Result{}, fmt.Errorf("set the downloaded chapters aside: %w", err)
		}
	}
	kept := !redownload
	defer func() {
		if !kept {
			im.restoreCache(existing.JobDir)
		}
	}()

	j, err := im.jobs.Plan(ctx, src, job.Request{
		BookID: remoteID, EditionID: opts.EditionID, WithImages: true,
		From: opts.FromChapter, To: opts.ToChapter, AllowEmpty: translated,
	})
	if err != nil {
		return Result{}, fmt.Errorf("plan the download: %w", im.explain(err))
	}
	if err := im.ownCover(j); err != nil {
		return Result{}, fmt.Errorf("put the owner's cover in: %w", err)
	}

	// What the cache already holds, and what this run will fetch. Without this
	// there is no way to answer the one question a serial raises — why is it
	// downloading again? — since the cache is keyed by the site, the book and
	// the translation, and any of the three shifting starts a fresh directory.
	was := j.State()
	before := j.Progress()
	if again != nil {
		if err := j.Forget(again.Index); err != nil {
			return Result{}, fmt.Errorf("drop the old translation of chapter %d: %w", again.Index, err)
		}
		opts.Rebuild = true
	}
	slog.Info("importing from the web",
		"url", rawURL, "edition", opts.EditionID, "job", filepath.Base(j.Dir()),
		"from_chapter", opts.FromChapter, "to_chapter", opts.ToChapter,
		"chapters", before.Total, "already_here", before.Done, "to_fetch", before.Left(),
		"token", im.HasToken())

	download, stopDownload := context.WithCancel(ctx)
	defer stopDownload()
	if paused {
		stopDownload()
	}
	onChapter := func(e job.Event) {
		if opts.onProgress != nil {
			opts.onProgress(e)
		}
		if im.paused(ctx, rawURL, opts.EditionID) {
			stopDownload()
		}
	}
	err = j.Download(download, src, job.DownloadOptions{OnChapter: onChapter})
	switch {
	case err == nil:
	case ctx.Err() == nil && download.Err() != nil:
		slog.Info("download paused", "url", rawURL)
		if redownload {
			return Result{}, errPaused
		}
	default:
		// A partial download is still worth assembling: a serial that is missing
		// its newest chapter is better on the reader than nothing at all.
		slog.Warn("download did not finish", "url", rawURL, "err", err)
		im.recordError(ctx, existing, err)
		if redownload {
			return Result{}, fmt.Errorf("download the book again: %w", err)
		}
	}
	if redownload {
		kept = true
		im.dropCacheAside(existing.JobDir)
	}

	after := j.Progress()
	if fetched := after.Done - before.Done; fetched > 0 {
		slog.Info("downloaded chapters", "url", rawURL, "fetched", fetched,
			"have", after.Done, "of", after.Total)
	}

	state := j.State()
	epubPath := im.bookPath(j.Dir(), state.Book.Title)
	added := newlyDone(was.Chapters, state.Chapters)
	if redownload {
		added, before = nil, after
	}

	unchanged := alreadyKnown && existing.covers(opts) && fileExists(epubPath)
	sig := ""
	switch {
	case !unchanged:
	case opts.Rebuild || opts.Redownload:
		sig = buildSignature(j, src, state)
		unchanged = existing.BuildSig == sig
	default:
		unchanged = len(added) == 0
	}

	// Nothing about the book moved, so the file must not move either.
	//
	// Assembling it again would give it a new mtime, rewrite the cover beside
	// it, bump metadata_rev through the cover's image id and make every device
	// fetch a book whose text is exactly what it already holds — and throw away
	// the cached kepub on the way, since that is keyed by the file's mtime.
	if unchanged {
		im.recordCheck(ctx, existing.SourceBookID)
		im.recordProgress(ctx, src, remoteID, existing.SourceBookID, opts)
		slog.Info("no new chapters", "url", rawURL, "title", state.Book.Title,
			"chapters", after.Done)
		return Result{
			BookID:   existing.BookID,
			Title:    state.Book.Title,
			Chapters: after.Done,
			Missing:  after.Left(),
			Size:     sizeOf(epubPath),
		}, nil
	}

	pictures, err := imagex.NewResizer(filepath.Join(j.Dir(), "resized"), pictureMaxSide, pictureQuality)
	if err != nil {
		return Result{}, fmt.Errorf("prepare the pictures: %w", err)
	}

	built, err := j.BuildFile(ctx, src, epubPath, job.BuildOptions{
		Optimizer: pictures,
		OnWarning: func(msg string) { slog.Debug("assembling book", "url", rawURL, "warning", msg) },
	})
	if err != nil {
		return Result{}, fmt.Errorf("assemble the book: %w", err)
	}

	if sig == "" {
		sig = buildSignature(j, src, state)
	}

	bookID, sourceBookID, err := im.record(ctx, sourceID, src.ID(), remoteID, rawURL,
		opts, j, epubPath, state, sig)
	if err != nil {
		return Result{}, err
	}

	change := changeOf(alreadyKnown, before.Done, after.Done, added)
	if again != nil && change.Kind == EventMetadata {
		change.Kind, change.Detail = EventRetranslated, chapterTitle(state.Chapters, again.Index)
	}
	im.addEvent(ctx, sourceBookID, change)
	im.recordProgress(ctx, src, remoteID, sourceBookID, opts)
	if im.onRebuilt != nil {
		im.onRebuilt()
	}

	return Result{
		BookID:   bookID,
		Title:    state.Book.Title,
		Chapters: built.Chapters,
		Missing:  built.Missing,
		Size:     built.Size,
		New:      !alreadyKnown,
		Added:    len(added),
		Rebuilt:  true,
	}, nil
}

// changeOf says what this run turned out to be, for the history.
//
// A rebuild with no new chapters is a metadata change — a retitled book, a
// replaced cover, a chapter renamed upstream — and worth naming as such, since
// it still costs every device a re-download and the question will be why.
func changeOf(alreadyKnown bool, before, after int, added []job.ChapterState) Event {
	e := Event{Before: before, After: after, Kind: EventMetadata}
	switch {
	case !alreadyKnown:
		e.Kind = EventImported
	case len(added) > 0:
		e.Kind = EventChapters
	}
	e.Detail = namesOf(added)
	return e
}

func chapterTitle(chapters []job.ChapterState, index int) string {
	for _, ch := range chapters {
		if ch.Index == index {
			return ch.Title()
		}
	}
	return ""
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func sizeOf(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// Refresh re-runs the import behind a book, picking up new chapters.
func (im *Importer) Refresh(ctx context.Context, bookID string) (Result, error) {
	url, opts, err := im.linkOf(ctx, bookID)
	if errors.Is(err, sql.ErrNoRows) {
		return Result{}, fmt.Errorf("that book was not imported from a link")
	}
	if err != nil {
		return Result{}, err
	}
	return im.run(ctx, url, opts)
}

// Imported is a book that came from a link, as the interface lists it.
type Imported struct {
	BookID        string
	SourceBookID  int64
	URL           string
	EditionID     string
	Provider      string
	JobDir        string
	Title         string
	ChaptersTotal int
	ChaptersDone  int
	FromChapter   int
	ToChapter     int
	LastError     string
	UpdatedAt     string
	// CheckedAt is when the site was last asked, which is not when the book last
	// changed: a serial is checked every few hours and updated every few weeks.
	CheckedAt string
	Paused    bool
	Priority  int

	Translation *source.Progress
}

func (im *Importer) List(ctx context.Context) ([]Imported, error) {
	rows, err := im.store.Reader().QueryContext(ctx, `
		select coalesce(sb.book_id, ''), w.source_book_id, w.url, w.edition_id, w.provider,
		       w.job_dir, sb.title, w.chapters_total, w.chapters_done, w.last_error,
		       w.updated_at, w.checked_at, w.from_chapter, w.to_chapter, w.paused, w.priority,
		       w.translation_total, w.translation_done, w.translation_next, w.translation_queued
		from web_imports w
		join source_books sb on sb.id = w.source_book_id
		order by w.updated_at desc`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []Imported
	for rows.Next() {
		var i Imported
		var total sql.NullInt64
		var p source.Progress
		if err := rows.Scan(&i.BookID, &i.SourceBookID, &i.URL, &i.EditionID, &i.Provider,
			&i.JobDir, &i.Title, &i.ChaptersTotal, &i.ChaptersDone, &i.LastError,
			&i.UpdatedAt, &i.CheckedAt, &i.FromChapter, &i.ToChapter, &i.Paused, &i.Priority,
			&total, &p.Translated, &p.Next, &p.Queued); err != nil {
			return nil, err
		}
		if total.Valid {
			p.Total = int(total.Int64)
			i.Translation = &p
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

type importRow struct {
	SourceBookID int64
	BookID       string
	JobDir       string
	FromChapter  int
	ToChapter    int
	BuildSig     string
}

func (r *importRow) covers(opts ImportOptions) bool {
	return r.FromChapter == opts.FromChapter && r.ToChapter == opts.ToChapter
}

func (im *Importer) existingImport(ctx context.Context, rawURL, editionID string) (*importRow, error) {
	var r importRow
	err := im.store.Reader().QueryRowContext(ctx, `
		select w.source_book_id, coalesce(sb.book_id, ''), w.job_dir,
		       w.from_chapter, w.to_chapter, w.build_sig
		from web_imports w
		join source_books sb on sb.id = w.source_book_id
		where w.url = ? and w.edition_id = ?`,
		rawURL, editionID).Scan(&r.SourceBookID, &r.BookID, &r.JobDir,
		&r.FromChapter, &r.ToChapter, &r.BuildSig)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// webSource returns the single source that owns imported books, creating it on
// first use. Its library path is where the assembled EPUBs live, so ordinary
// file resolution finds them.
func (im *Importer) webSource(ctx context.Context) (int64, error) {
	var id int64
	err := im.store.Reader().QueryRowContext(ctx,
		`SELECT id FROM sources WHERE kind = ? LIMIT 1`, SourceKind).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	src := &store.Source{
		Name: "Imported from the web", LibraryPath: im.booksDir,
		// A high number so a real Calibre copy of the same book wins.
		Priority: 900, Enabled: true, ShareAll: true, ScanIntervalSec: 24 * 3600,
	}
	if id, err = store.CreateSource(ctx, im.store.Writer(), src); err != nil {
		return 0, err
	}
	if _, err := im.store.Writer().ExecContext(ctx,
		`UPDATE sources SET kind = ?, last_status = ? WHERE id = ?`,
		SourceKind, store.SourceStatusOK, id); err != nil {
		return 0, err
	}
	return id, nil
}

// record files the assembled book as an ordinary source row and attaches it to
// a canonical book.
func (im *Importer) record(ctx context.Context, sourceID int64, provider, remoteID, rawURL string,
	opts ImportOptions, j *job.Job, epubPath string, state job.State, buildSig string) (string, int64, error) {
	defer im.events.Publish(events.Imports, events.Library)

	fi, err := os.Stat(epubPath)
	if err != nil {
		return "", 0, err
	}
	rel, err := filepath.Rel(im.booksDir, epubPath)
	if err != nil {
		return "", 0, err
	}

	editionID := opts.EditionID
	authors, _ := json.Marshal(state.Book.Authors)
	progress := j.Progress()

	sb := &store.SourceBook{
		SourceID: sourceID,
		// Web books have no Calibre id of their own. A stable hash of the link
		// gives each one a distinct slot in the (source, calibre_id) key.
		CalibreID:       calibreIDFor(identityURL(rawURL, editionID)),
		Title:           state.Book.Title,
		SortTitle:       state.Book.Title,
		AuthorsJSON:     string(authors),
		AuthorSort:      firstAuthor(state.Book.Authors),
		DescriptionHTML: descriptionHTML(state.Book.Description),
		Publisher:       state.Book.Publisher,
		Language:        state.Book.Language,
		IdentifiersJSON: `{}`,
		TagsJSON:        `[]`,
		RelPath:         filepath.ToSlash(filepath.Dir(rel)),
		WebURL:          identityURL(rawURL, editionID),
	}
	// The cover lives inside the assembled file and nowhere else, so it is
	// written out beside it — the same shape a Calibre library has, which means
	// nothing downstream has to know where the book came from.
	sb.CoverRelPath, sb.CoverMtime = store.ExtractCover(im.booksDir, epubPath)
	sb.MetaHash = fmt.Sprintf("%s|%d|%d", rawURL, progress.Done, fi.Size())

	var bookID string
	err = im.store.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := store.UpsertSourceBook(ctx, tx, sb); err != nil {
			return err
		}
		files := []store.SourceBookFile{{
			Format:    "EPUB",
			RelPath:   filepath.ToSlash(rel),
			Size:      fi.Size(),
			FileMtime: fi.ModTime().UnixNano(),
			Present:   true,
			// Assembled by novelkit, so it is reflowable by construction; no
			// need to open it again to find that out.
			Layout: store.LayoutReflowable,
		}}
		if err := store.ReplaceSourceBookFiles(ctx, tx, sb.ID, files); err != nil {
			return err
		}

		if bookID, err = ingest.Attach(ctx, tx, sb); err != nil {
			return err
		}
		if err := store.SetSourceBookBookID(ctx, tx, sb.ID, bookID); err != nil {
			return err
		}

		now := store.Now()
		if _, err := tx.ExecContext(ctx, `
			insert into web_imports (source_book_id, url, provider, remote_book_id,
			                         edition_id, job_dir, chapters_total, chapters_done,
			                         last_error, created_at, updated_at, checked_at,
			                         from_chapter, to_chapter, build_sig, priority)
			values (?,?,?,?,?,?,?,?,'',?,?,?,?,?,?,
			        (select coalesce(max(priority), 0) + 1 from web_imports))
			on conflict(source_book_id) do update set
				build_sig      = excluded.build_sig,
				chapters_total = excluded.chapters_total,
				chapters_done  = excluded.chapters_done,
				job_dir        = excluded.job_dir,
				last_error     = '',
				checked_at     = excluded.checked_at,
				updated_at     = excluded.updated_at`,
			sb.ID, rawURL, provider, remoteID, editionID,
			filepath.Base(j.Dir()), progress.Total, progress.Done, now, now,
			now, opts.FromChapter, opts.ToChapter, buildSig); err != nil {
			return err
		}

		resolved, err := store.ResolveBookID(ctx, tx, bookID)
		if err != nil {
			return err
		}
		return ingest.Resolve(ctx, tx, resolved)
	})
	return bookID, sb.ID, err
}

const (
	pictureMaxSide = 1872
	pictureQuality = 82
)

const cacheAside = ".before"

func (im *Importer) setCacheAside(jobDir string) error {
	dir := filepath.Join(im.jobs.Root(), jobDir)
	if !dirExists(dir) {
		return nil
	}
	return os.Rename(dir, dir+cacheAside)
}

func (im *Importer) restoreCache(jobDir string) {
	dir := filepath.Join(im.jobs.Root(), jobDir)
	if !dirExists(dir + cacheAside) {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		slog.Warn("removing a half-finished download", "dir", dir, "err", err)
		return
	}
	if err := os.Rename(dir+cacheAside, dir); err != nil {
		slog.Warn("putting the downloaded chapters back", "dir", dir, "err", err)
	}
}

func (im *Importer) dropCacheAside(jobDir string) {
	dir := filepath.Join(im.jobs.Root(), jobDir) + cacheAside
	if err := os.RemoveAll(dir); err != nil {
		slog.Warn("removing the replaced chapters", "dir", dir, "err", err)
	}
}

func dirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func (im *Importer) recordError(ctx context.Context, existing *importRow, cause error) {
	defer im.events.Publish(events.Imports)
	if existing == nil {
		return
	}
	_, _ = im.store.Writer().ExecContext(ctx,
		`UPDATE web_imports SET last_error = ?, checked_at = ?, updated_at = ?
		 WHERE source_book_id = ?`,
		cause.Error(), store.Now(), store.Now(), existing.SourceBookID)
	im.addEvent(ctx, existing.SourceBookID, Event{Kind: EventError, Detail: cause.Error()})
}

// recordCheck marks a book as looked at without touching anything a device can
// see. It is the whole point of the signature: the site was asked, the answer
// was "nothing new", and the library stays where it was.
func (im *Importer) recordCheck(ctx context.Context, sourceBookID int64) {
	defer im.events.Publish(events.Imports)
	if _, err := im.store.Writer().ExecContext(ctx,
		`update web_imports set checked_at = ?, last_error = '' where source_book_id = ?`,
		store.Now(), sourceBookID); err != nil {
		slog.Warn("recording a check for new chapters", "err", err)
	}
}

// bookPath keeps each book in its own directory named after the download cache,
// so two titles with the same name cannot collide.
func (im *Importer) bookPath(jobDir, title string) string {
	dir := filepath.Base(jobDir)
	return filepath.Join(im.booksDir, dir, safeFilename(title)+".epub")
}

func safeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 0x20 || r == 0x7f:
		case strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if len(out) > 100 {
		out = strings.TrimSpace(out[:100])
	}
	if out == "" {
		out = "book"
	}
	return out
}

func firstAuthor(authors []string) string {
	if len(authors) == 0 {
		return ""
	}
	return authors[0]
}

func descriptionHTML(plain string) string {
	var b strings.Builder
	for p := range strings.SplitSeq(plain, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString("<p>")
			b.WriteString(strings.ReplaceAll(html.EscapeString(p), "\n", "<br/>"))
			b.WriteString("</p>")
		}
	}
	return b.String()
}

// identityURL is what an imported book is identified by. The translation is
// part of it: two translations of one title are different texts, with different
// wording and often different chapter numbering, so treating them as one book
// would mean each import silently replaced the other.
func identityURL(rawURL, editionID string) string {
	if editionID == "" {
		return rawURL
	}
	return rawURL + "#" + editionID
}

// calibreIDFor derives a stable positive integer from a link, so an imported
// book keeps the same (source, calibre_id) slot across runs.
func calibreIDFor(rawURL string) int64 {
	var h uint64 = 1469598103934665603
	for i := range len(rawURL) {
		h ^= uint64(rawURL[i])
		h *= 1099511628211
	}
	return int64(h&0x7fffffffffff) + 1
}

var _ = time.Now

var (
	lookupTimeout   = 2 * time.Minute
	challengeWindow = 30 * time.Second
)

func (im *Importer) browserNotice(site string, n all.Notice) {
	slog.Debug(site, "kind", n.Kind, "msg", n.Message, "attempt", n.Attempt)
	if n.Kind == "challenge" {
		select {
		case im.challenged <- struct{}{}:
		default:
		}
	}
}

func (im *Importer) lookupBook(ctx context.Context, src novel.Source, remoteID string) (*novel.Book, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	select {
	case <-im.challenged:
	default:
	}
	blocked := make(chan struct{})
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-im.challenged:
		case <-done:
			return
		}
		select {
		case <-time.After(challengeWindow):
			close(blocked)
			cancel()
		case <-done:
		}
	}()
	book, err := src.Book(ctx, remoteID)
	if err == nil {
		return book, nil
	}
	select {
	case <-blocked:
		return nil, ErrSiteBlocked
	default:
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, ErrSiteSlow
	}
	return nil, err
}

func (im *Importer) coverFile(jobDir string) string {
	return filepath.Join(filepath.Dir(im.booksDir), "covers", jobDir+".jpg")
}

func (im *Importer) ownCover(j *job.Job) error {
	st := j.State()
	if st.Cover == nil {
		return nil
	}
	asset := filepath.Join(j.Dir(), "assets", st.Cover.File)
	site := asset + ".site"
	data, err := os.ReadFile(im.coverFile(filepath.Base(j.Dir())))
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Rename(site, asset); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := os.Stat(site); errors.Is(err, fs.ErrNotExist) {
		if err := os.Rename(asset, site); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return os.WriteFile(asset, data, 0o644)
}

func (im *Importer) jobDirOf(ctx context.Context, bookID string) (string, error) {
	var dir string
	err := im.store.Reader().QueryRowContext(ctx, `
		select w.job_dir from web_imports w
		join source_books sb on sb.id = w.source_book_id
		where sb.book_id = ? limit 1`, bookID).Scan(&dir)
	return dir, err
}

func (im *Importer) CoverState(ctx context.Context, bookID string) (editable, own bool) {
	dir, err := im.jobDirOf(ctx, bookID)
	if err != nil {
		return false, false
	}
	_, err = os.Stat(im.coverFile(dir))
	return true, err == nil
}

func (im *Importer) SetCover(ctx context.Context, bookID string, jpeg []byte) error {
	dir, err := im.jobDirOf(ctx, bookID)
	if err != nil {
		return err
	}
	path := im.coverFile(dir)
	if jpeg == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, jpeg, 0o644)
}

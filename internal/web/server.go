package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fess932/novelkit/markup"

	"github.com/fess932/kobibri/internal/covers"
	"github.com/fess932/kobibri/internal/ebookconv"
	"github.com/fess932/kobibri/internal/events"
	"github.com/fess932/kobibri/internal/ingest"
	"github.com/fess932/kobibri/internal/kepubconv"
	"github.com/fess932/kobibri/internal/kobo"
	"github.com/fess932/kobibri/internal/player"
	"github.com/fess932/kobibri/internal/store"
	"github.com/fess932/kobibri/internal/textindex"
	"github.com/fess932/kobibri/internal/upload"
	"github.com/fess932/kobibri/internal/webimport"
)

//go:embed templates/*.gohtml static/*
var assets embed.FS

// Server renders the browser interface.
type Server struct {
	store     *store.Store
	scanner   *ingest.Scanner
	scheduler *ingest.Scheduler
	kepub     *kepubconv.Cache
	covers    *covers.Cache
	prewarmer *kepubconv.Prewarmer
	imports   *webimport.Importer
	ebook     *ebookconv.Cache
	uploads   *upload.Store
	index     *textindex.Builder
	// cacheDir holds converted files and scaled covers, so purging a book can
	// take its derived files with it.
	cacheDir string
	// basicAuth serves the catalogue, which a reading app reaches with a
	// username and password rather than a browser session.
	basicAuth *basicAuthCache
	// background outlives a request: a download must not be abandoned because
	// the browser navigated away.
	background context.Context

	baseURL    string
	listenAddr string
	templates  *template.Template
	// apiDoc is the Kobo API reference, parsed once. A specification that will
	// not parse is a broken build; finding that out when someone opens the page
	// is finding out too late.
	apiDoc *kobo.APIDoc
	events *events.Bus
}

type Options struct {
	Store     *store.Store
	Scanner   *ingest.Scanner
	Scheduler *ingest.Scheduler
	Kepub     *kepubconv.Cache
	Covers    *covers.Cache
	Prewarmer *kepubconv.Prewarmer
	Imports   *webimport.Importer
	Events    *events.Bus
	Ebook     *ebookconv.Cache
	Uploads   *upload.Store
	// Index measures books so a reading position can be counted in words.
	Index *textindex.Builder
	// CacheDir is where converted files and scaled covers live.
	CacheDir   string
	BaseURL    string
	ListenAddr string
	// AdminPassword creates the first account on a fresh install.
	AdminPassword string
}

func New(ctx context.Context, opts Options) (*Server, error) {
	s := &Server{
		store: opts.Store, scanner: opts.Scanner, scheduler: opts.Scheduler,
		kepub: opts.Kepub, covers: opts.Covers, prewarmer: opts.Prewarmer,
		imports: opts.Imports, ebook: opts.Ebook, uploads: opts.Uploads,
		index:    opts.Index,
		cacheDir: opts.CacheDir, background: ctx,
		basicAuth: newBasicAuthCache(60 * time.Second), events: opts.Events,
		baseURL: strings.TrimSuffix(opts.BaseURL, "/"), listenAddr: opts.ListenAddr,
	}

	tmpl, err := template.New("").Funcs(templateFuncs()).ParseFS(assets, "templates/*.gohtml")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	s.templates = tmpl

	if s.apiDoc, err = kobo.ParseOpenAPI(); err != nil {
		return nil, fmt.Errorf("parse the Kobo API document: %w", err)
	}

	if err := s.bootstrapAdmin(ctx, opts.AdminPassword); err != nil {
		return nil, err
	}
	if err := loadReadPassKey(ctx, s.store); err != nil {
		return nil, err
	}
	return s, nil
}

// Mount returns the handler for the browser interface.
func (s *Server) Mount() http.Handler {
	mux := http.NewServeMux()

	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /static/", http.StripPrefix("/static/",
		cacheStatic(http.FileServer(http.FS(static)))))
	mux.Handle("GET /static/player/", http.StripPrefix("/static/player/",
		cacheStatic(http.FileServer(http.FS(player.Assets)))))

	mux.HandleFunc("POST /language", s.handleLanguage)

	mux.HandleFunc("GET /login", s.handleLoginForm)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.requireLogin(s.handleLogout))

	mux.HandleFunc("GET /{$}", s.requireLogin(s.handleDashboard))

	mux.HandleFunc("GET /sources", s.requireAdmin(s.handleSources))
	mux.HandleFunc("POST /sources", s.requireAdmin(s.emits(s.handleCreateSource, events.Sources, events.Library)))
	// A literal beats a wildcard in ServeMux, so this does not collide with
	// POST /sources/{id}/... — but it does have to be a distinct path shape.
	mux.HandleFunc("POST /sources/collections", s.requireAdmin(s.emits(s.handleSetCollections, events.Sources, events.Library)))
	mux.HandleFunc("POST /sources/{id}/scan", s.requireAdmin(s.emits(s.handleScanSource, events.Sources, events.Library)))
	mux.HandleFunc("POST /sources/{id}/enabled", s.requireAdmin(s.emits(s.handleToggleSource, events.Sources, events.Library)))
	mux.HandleFunc("POST /sources/{id}/delete", s.requireAdmin(s.emits(s.handleDeleteSource, events.Sources, events.Library)))
	mux.HandleFunc("POST /sources/{id}/edit", s.requireAdmin(s.emits(s.handleEditSource, events.Sources, events.Library)))
	mux.HandleFunc("POST /sources/{id}/columns", s.requireAdmin(s.emits(s.handleSetColumns, events.Sources, events.Library)))
	mux.HandleFunc("POST /sources/{id}/sharing", s.requireAdmin(s.emits(s.handleSetSharing, events.Sources, events.Library)))

	mux.HandleFunc("GET /api", s.requireLogin(s.handleAPIDocs))
	mux.HandleFunc("GET /api/kobo.json", s.requireLogin(s.handleAPISpec))

	mux.HandleFunc("GET /stats", s.requireLogin(s.handleStats))
	mux.HandleFunc("GET /library", s.requireLogin(s.handleLibrary))
	mux.HandleFunc("GET /series", s.requireLogin(s.handleSeries))
	mux.HandleFunc("GET /series/{uuid}", s.requireLogin(s.handleSeriesOne))
	mux.HandleFunc("POST /books/{id}/series", s.requireAdmin(s.emits(s.handleSetSeries, events.Library)))
	mux.HandleFunc("GET /duplicates", s.requireAdmin(s.handleDuplicates))
	mux.HandleFunc("GET /books/{id}", s.requireLogin(s.handleBook))
	mux.HandleFunc("POST /books/{id}/hidden", s.requireAdmin(s.emits(s.handleToggleHidden, events.Library)))
	mux.HandleFunc("POST /books/{id}/convert", s.requireAdmin(s.emits(s.handleRebuildKepub, events.Library)))
	mux.HandleFunc("POST /books/{id}/delete", s.requireAdmin(s.emits(s.handleDeleteBook, events.Library)))
	mux.HandleFunc("POST /books/{id}/split/{sb}", s.requireAdmin(s.emits(s.handleSplit, events.Library)))
	mux.HandleFunc("POST /books/{id}/rejoin/{sb}", s.requireAdmin(s.emits(s.handleRejoin, events.Library)))
	mux.HandleFunc("GET /books/{id}/download/{format}", s.requireLogin(s.handleDownload))
	mux.HandleFunc("GET /books/{id}/cover", s.requireLogin(s.handleCover))
	mux.HandleFunc("GET /books/{id}/read", s.requireLogin(s.handleRead))
	// Files inside the book keep the paths they have in the zip, so the relative
	// links between them resolve without being rewritten.
	mux.HandleFunc("GET /books/{id}/read/{path...}", s.requireLogin(s.handleReadAsset))
	mux.HandleFunc("GET /books/{id}/page/{pass}/{look}/{path...}", s.handleReadPage)

	mux.HandleFunc("GET /uploads", s.requireLogin(s.handleUploads))
	mux.HandleFunc("POST /uploads", s.requireLogin(s.emits(s.handleUpload, events.Uploads, events.Library)))
	mux.HandleFunc("POST /uploads/{id}/remove", s.requireLogin(s.emits(s.handleUploadRemove, events.Uploads, events.Library)))

	mux.HandleFunc("GET /events", s.requireLogin(s.handleEvents))

	mux.HandleFunc("GET /imports", s.requireLogin(s.handleImports))
	mux.HandleFunc("POST /imports/lookup", s.requireLogin(s.handleImportLookup))
	mux.HandleFunc("GET /imports/lookup", s.requireLogin(s.handleImportLookupRevisited))
	mux.HandleFunc("POST /imports", s.requireLogin(s.emits(s.handleImportStart, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/refresh", s.requireLogin(s.emits(s.handleImportRefresh, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/cover", s.requireLogin(s.emits(s.handleCoverUpload, events.Imports, events.Library)))
	mux.HandleFunc("POST /imports/{id}/cover/reset", s.requireLogin(s.emits(s.handleCoverReset, events.Imports, events.Library)))
	mux.HandleFunc("POST /imports/{id}/rebuild", s.requireLogin(s.emits(s.handleImportRebuild, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/range", s.requireLogin(s.emits(s.handleImportRange, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/redownload", s.requireLogin(s.emits(s.handleImportRedownload, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/pause", s.requireLogin(s.emits(s.handleImportPause, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/queue/{kind}/{dir}", s.requireAdmin(s.emits(s.handleQueueMove, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/resume", s.requireLogin(s.emits(s.handleImportResume, events.Imports)))
	mux.HandleFunc("POST /imports/token", s.requireAdmin(s.emits(s.handleImportToken, events.Imports)))
	mux.HandleFunc("GET /imports/{id}/publish", s.requireLogin(s.handlePublish))
	mux.HandleFunc("POST /imports/{id}/publish/details", s.requireLogin(s.emits(s.handlePublishDetails, events.Imports, events.Library)))
	mux.HandleFunc("GET /imports/{id}/publish/chapters.zip", s.requireLogin(s.handlePublishZip))
	mux.HandleFunc("GET /imports/{id}/publish/{pass}/chapters.json", s.handleSiteChapters)
	mux.HandleFunc("GET /imports/{id}/publish/{pass}/chapters/{file}", s.handleSiteChapter)
	mux.HandleFunc("POST /imports/{id}/chapters/{index}/retranslate", s.requireLogin(s.emits(s.handleRetranslate, events.Imports)))
	mux.HandleFunc("GET /imports/in-work", s.requireLogin(s.handleInWork))
	mux.HandleFunc("GET /imports/{id}/audio/{index}", s.requireLogin(s.handleChapterAudio))
	mux.HandleFunc("GET /imports/{id}/audio/{index}/track", s.requireLogin(s.handleChapterTrack))
	mux.HandleFunc("POST /imports/{id}/chapters/{index}/voice", s.requireLogin(s.emits(s.handleVoiceChapter, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/voice/make", s.requireLogin(s.emits(s.handleVoiceMake, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/voice/keep", s.requireLogin(s.emits(s.handleVoiceKeep, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/voice/use", s.requireLogin(s.emits(s.handleVoiceUse, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/voice/upload", s.requireLogin(s.emits(s.handleVoiceUpload, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/voice/on", s.requireLogin(s.emits(s.handleVoicing, events.Imports)))
	mux.HandleFunc("GET /imports/{id}/voice/candidates/{seed}", s.requireLogin(s.handleVoiceCandidate))
	mux.HandleFunc("POST /imports/{id}/voices/{voice}/rename", s.requireLogin(s.emits(s.handleVoiceRename, events.Imports)))
	mux.HandleFunc("POST /imports/{id}/voices/{voice}/delete", s.requireLogin(s.emits(s.handleVoiceDelete, events.Imports)))
	mux.HandleFunc("GET /voices/{voice}", s.requireLogin(s.handleVoiceFile))

	mux.HandleFunc("GET /devices", s.requireLogin(s.handleDevices))
	mux.HandleFunc("POST /devices/tokens", s.requireLogin(s.emits(s.handleIssueToken, events.Devices)))
	mux.HandleFunc("POST /devices/tokens/{hash}/revoke", s.requireLogin(s.emits(s.handleRevokeToken, events.Devices)))
	mux.HandleFunc("POST /devices/{id}/resend", s.requireLogin(s.emits(s.handleResendLibrary, events.Devices)))
	mux.HandleFunc("POST /devices/{id}/tombstones/{book}/forget", s.requireLogin(s.emits(s.handleForgetTombstone, events.Devices)))

	s.mountOPDS(mux)

	mux.HandleFunc("GET /users", s.requireAdmin(s.handleUsers))
	mux.HandleFunc("POST /users", s.requireAdmin(s.emits(s.handleCreateUser, events.Users)))
	mux.HandleFunc("POST /users/{id}/password", s.requireAdmin(s.emits(s.handleSetPassword, events.Users)))
	mux.HandleFunc("POST /users/{id}/delete", s.requireAdmin(s.emits(s.handleDeleteUser, events.Users)))

	return mux
}

// page is the data every template receives.
type page struct {
	Title   string
	Nav     string
	User    *store.User
	CSRF    string
	Flash   string
	Error   string
	BaseURL string
	Lang    Lang
	Data    any

	LiveURL     string
	LiveTrigger string

	InWork *inWork
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, p page) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, name, s.pageFor(r, name, p)); err != nil {
		slog.Error("rendering page", "template", name, "err", err)
	}
}

func (s *Server) pageFor(r *http.Request, name string, p page) page {
	if u := userFrom(r.Context()); u != nil {
		p.User = u
	}
	if sess := sessionFrom(r.Context()); sess != nil {
		p.CSRF = sess.CSRF
	}
	p.Lang = langOf(r)
	// A flash carries a catalogue key when the message is fixed, and literal
	// text when it has to name a library or a count. Translating only what is a
	// known key handles both without the caller having to say which it is.
	if p.Flash == "" {
		p.Flash = T(p.Lang, r.URL.Query().Get("ok"))
	}
	if p.Error == "" {
		p.Error = T(p.Lang, r.URL.Query().Get("err"))
	}
	p.BaseURL = s.publicBase(r)
	if incomingNav(p.Nav) && s.imports != nil {
		p.InWork = s.inWork(r.Context())
	}
	if topics := pageTopics[name]; len(topics) > 0 && r.Method == http.MethodGet {
		q := r.URL.Query()
		q.Del("ok")
		q.Del("err")
		p.LiveURL = r.URL.Path
		if enc := q.Encode(); enc != "" {
			p.LiveURL += "?" + enc
		}
		p.LiveTrigger = listensTo(topics)
	}
	return p
}

func incomingNav(nav string) bool {
	return nav == "uploads" || nav == "sources" || strings.HasPrefix(nav, "imports")
}

// publicBase is the URL a device should be pointed at.
func (s *Server) publicBase(r *http.Request) string {
	if s.baseURL != "" {
		return s.baseURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// redirect sends the browser back with a message, so a POST never leaves a
// resubmittable page in history.
func redirect(w http.ResponseWriter, r *http.Request, path, ok, errMsg string) {
	if !strings.Contains(path, "?") {
		path = keepListPage(r, path)
	}
	q := url.Values{}
	if ok != "" {
		q.Set("ok", ok)
	}
	if errMsg != "" {
		q.Set("err", errMsg)
	}
	if len(q) > 0 {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + q.Encode()
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func urlEscape(s string) string { return url.QueryEscape(s) }

func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"t":     T,
		"blurb": blurb,
		"dict":  templateDict,
		"asset": assetPath,
		"topics": func() string {
			names := make([]string, len(events.All))
			for i, t := range events.All {
				names[i] = string(t)
			}
			return strings.Join(names, " ")
		},
		"msg":  Msg,
		"join": strings.Join,
		"langs": func() []struct {
			Code Lang
			Name string
		} {
			return Languages
		},
		"authors":     formatAuthors,
		"ago":         agoTime,
		"since":       sinceTime,
		"timePhrases": timePhrases,
		"dur":         humanDuration,
		"bytes":       humanBytes,
		"num":         humanNumber,
		"shortID":     func(s string) string { return firstN(s, 8) },
		"pct": func(a, b int) int {
			if b == 0 {
				return 0
			}
			return a * 100 / b
		},
		"add": func(a, b int) int { return a + b },
		// The overview, the books and the series are one section of the
		// interface split three ways. Both the spine and the strip along the
		// top ask this, so which pages belong together is decided once.
		"libraryNav": func(nav string) bool {
			return nav == "dashboard" || nav == "library" || nav == "series"
		},
		"incomingNav": incomingNav,
		"hm":          humanMinutes,
		"rate":        func(v float64) int { return int(v + 0.5) },
		"date":        localDate,
		"clock":       func(t time.Time) string { return t.Local().Format("15:04") },
		"hour":        func(h int) string { return fmt.Sprintf("%02d", h) },
		"share":       func(v float64) int { return int(v*100 + 0.5) },
		"seriesOf":    formatSeries,
		"hasPrefix":   strings.HasPrefix,
		"markdown":    renderProse,
	}
}

// authorList decodes the stored JSON array.
func authorList(authorsJSON string) []string {
	var authors []string
	if err := json.Unmarshal([]byte(authorsJSON), &authors); err != nil {
		return nil
	}
	return authors
}

// formatAuthors turns the stored JSON array into something readable. It takes
// the language because both the fallback and the "and N others" tail are read
// by a person.
func formatAuthors(lang Lang, authorsJSON string) string {
	authors := authorList(authorsJSON)
	switch {
	case len(authors) == 0:
		return T(lang, "book.unknownAuthor")
	case len(authors) > 2:
		return authors[0] + " " + T(lang, Msg("book.andOthers", strconv.Itoa(len(authors)-1)))
	}
	return strings.Join(authors, ", ")
}

func formatSeries(name string, index any) string {
	if name == "" {
		return ""
	}
	switch v := index.(type) {
	case float64:
		return fmt.Sprintf("%s #%g", name, v)
	}
	return name
}

// humanAgo renders a stored timestamp as elapsed time, which is what an
// operator actually wants to know about a scan or a sync.
func humanAgo(lang Lang, ts string) string {
	t := store.ParseTime(ts)
	if ts == "" || t.IsZero() {
		return T(lang, "time.never")
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return T(lang, "time.justNow")
	case d < time.Hour:
		return T(lang, Msg("time.minAgo", fmt.Sprint(int(d.Minutes()))))
	case d < 24*time.Hour:
		return T(lang, Msg("time.hAgo", fmt.Sprint(int(d.Hours()))))
	case d < 30*24*time.Hour:
		return T(lang, Msg("time.dAgo", fmt.Sprint(int(d.Hours()/24))))
	default:
		return localDate(lang, t)
	}
}

func agoTime(lang Lang, ts string) template.HTML {
	t := store.ParseTime(ts)
	text := template.HTMLEscapeString(humanAgo(lang, ts))
	if ts == "" || t.IsZero() {
		return template.HTML(text)
	}
	return template.HTML(`<time datetime="` + t.UTC().Format(time.RFC3339) + `" data-ago>` + text + `</time>`)
}

func sinceTime(lang Lang, t time.Time) template.HTML {
	text := template.HTMLEscapeString(humanDuration(lang, time.Since(t)))
	if t.IsZero() {
		return template.HTML(text)
	}
	return template.HTML(`<time datetime="` + t.UTC().Format(time.RFC3339) + `" data-since>` + text + `</time>`)
}

func timePhrases(lang Lang) string {
	phrase := func(key string) string { return T(lang, Msg(key, "{n}")) }
	b, _ := json.Marshal(map[string]string{
		"justNow": T(lang, "time.justNow"),
		"minAgo":  phrase("time.minAgo"), "hAgo": phrase("time.hAgo"), "dAgo": phrase("time.dAgo"),
		"sec": phrase("time.sec"), "min": phrase("time.min"), "h": phrase("time.h"),
	})
	return string(b)
}

func humanDuration(lang Lang, d time.Duration) string {
	switch {
	case d <= 0:
		return "—"
	case d < time.Minute:
		return T(lang, Msg("time.sec", fmt.Sprint(int(d.Seconds()))))
	case d < time.Hour:
		return T(lang, Msg("time.min", fmt.Sprint(int(d.Round(time.Minute).Minutes()))))
	case d < 48*time.Hour:
		h := int(d.Hours())
		m := int(d.Minutes()) - h*60
		return T(lang, Msg("time.h", fmt.Sprint(h))) + " " + T(lang, Msg("time.min", fmt.Sprint(m)))
	default:
		return T(lang, Msg("time.days", fmt.Sprint(int(d.Hours()/24))))
	}
}

// localDate keeps month names out of a page that is not in English. Russian
// gets digits rather than a transliterated "Aug", which is the wart the rest of
// the interface would otherwise inherit here.
func localDate(lang Lang, t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	if lang == LangRU {
		return t.Format("02.01.2006")
	}
	return t.Format("2 Jan 2006")
}

// humanMinutes renders a span of reading. Hours and minutes rather than a
// decimal: nobody reads for 1.4 hours.
func humanMinutes(lang Lang, minutes int) string {
	if minutes <= 0 {
		return "—"
	}
	if minutes < 60 {
		return fmt.Sprintf("%d %s", minutes, T(lang, "stats.min"))
	}
	h, m := minutes/60, minutes%60
	if m == 0 {
		return fmt.Sprintf("%d %s", h, T(lang, "stats.hr"))
	}
	return fmt.Sprintf("%d %s %d %s", h, T(lang, "stats.hr"), m, T(lang, "stats.min"))
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// humanNumber groups thousands with a thin space, which keeps columns readable
// without the noise of commas.
func humanNumber(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 4 {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteString(" ")
		}
		b.WriteRune(r)
	}
	return b.String()
}

// templateDict builds a map inline, which is how a sub-template is handed more
// than one value.
func templateDict(pairs ...any) map[string]any {
	out := map[string]any{}
	for i := 0; i+1 < len(pairs); i += 2 {
		key, ok := pairs[i].(string)
		if !ok {
			continue
		}
		out[key] = pairs[i+1]
	}
	return out
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func atoi64(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func blurb(description string) template.HTML {
	var b strings.Builder
	for p := range strings.SplitSeq(markup.HTML(description).PlainText(), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString("<p>")
			b.WriteString(strings.ReplaceAll(template.HTMLEscapeString(p), "\n", "<br>"))
			b.WriteString("</p>")
		}
	}
	return template.HTML(b.String())
}

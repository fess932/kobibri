package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/fess932/kobibri/internal/webimport"
)

type importsData struct {
	Pager pager
	// Live is where the live part of the page reloads itself from, page and all.
	Live string
	Tab  string
	// Link is what the person typed, kept so the form does not empty itself.
	Link string
	From int
	To   int
	// Editions is the list to choose from, once a link has been looked up.
	Editions []webimport.Edition
	Running  []webimport.Status
	Imported []webimport.Imported
	// History is what the checks have actually changed, newest first.
	History []webimport.Event
	Busy    bool
	Enabled bool
	// HasToken says whether an access token is stored, without revealing it.
	HasToken bool

	Translator webimport.TranslatorStatus
	Pending    []string
}

type queueRow struct {
	webimport.QueueEntry
	Left int
	Now  bool
}

// importHistoryShown is how much of the history one page carries. Long enough
// to cover a fortnight of a few serials, short enough to read.
const importHistoryShown = 2000

const (
	importsTranslating = ""
	importsWeb         = "web"
	importsAdd         = "add"
	importsHistory     = "history"
)

func importsTab(r *http.Request) string {
	switch tab := r.URL.Query().Get("tab"); tab {
	case importsWeb, importsAdd, importsHistory:
		return tab
	}
	return importsTranslating
}

func importsNav(tab string) string {
	if tab == importsTranslating {
		return "imports"
	}
	return "imports-" + tab
}

func (s *Server) handleImportPause(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}
	if err := s.imports.Pause(r.Context(), r.PathValue("id")); err != nil {
		redirect(w, r, "/imports", "", err.Error())
		return
	}
	redirect(w, r, "/imports", "flash.importPaused", "")
}

func (s *Server) handleImportResume(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}
	if err := s.imports.Resume(s.background, r.PathValue("id")); err != nil {
		redirect(w, r, "/imports", "", err.Error())
		return
	}
	redirect(w, r, "/imports", "flash.importResumed", "")
}

func (s *Server) handleImports(w http.ResponseWriter, r *http.Request) {
	s.renderImports(w, r, webimport.ImportOptions{}, r.URL.Query().Get("link"), nil, "", "")
}

// handleImportLookup answers the first half of the flow: given a link, ask the
// site which translations it carries.
//
// They are genuinely different texts — different wording, often different
// chapter numbering — so downloading one at random would be a coin toss.
func (s *Server) handleImportLookup(w http.ResponseWriter, r *http.Request) {
	link := strings.TrimSpace(r.FormValue("link"))
	if s.imports == nil || link == "" {
		redirect(w, r, "/imports?tab=add", "", "flash.needLink")
		return
	}

	chapters, ok := chapterRange(r)
	if !ok {
		redirect(w, r, "/imports?tab=add", "", "flash.badChapterRange")
		return
	}

	editions, err := s.imports.Editions(r.Context(), link)
	if err != nil {
		s.renderImports(w, r, chapters, link, nil, "", lookupError(langOf(r), err))
		return
	}

	// With exactly one translation there is nothing to choose; start at once.
	if len(editions) == 1 {
		chapters.EditionID = editions[0].ID
		s.imports.Start(s.background, link, chapters)
		redirect(w, r, "/imports", "flash.importStarted", "")
		return
	}

	s.renderImports(w, r, chapters, link, editions, "", "")
}

func lookupError(lang Lang, err error) string {
	switch {
	case errors.Is(err, webimport.ErrSiteBlocked):
		return T(lang, "imports.siteBlocked")
	case errors.Is(err, webimport.ErrSiteSlow):
		return T(lang, "imports.siteSlow")
	}
	return err.Error()
}

func (s *Server) handleImportLookupRevisited(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/imports?tab=add", "", "")
}

func chapterRange(r *http.Request) (webimport.ImportOptions, bool) {
	from, okFrom := chapterPosition(r.FormValue("from"))
	to, okTo := chapterPosition(r.FormValue("to"))
	if !okFrom || !okTo || (to > 0 && from > to) {
		return webimport.ImportOptions{}, false
	}
	return webimport.ImportOptions{FromChapter: from, ToChapter: to}, true
}

func chapterPosition(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= 0
}

// handleImportStart is the second half: a translation has been chosen.
func (s *Server) handleImportStart(w http.ResponseWriter, r *http.Request) {
	link := strings.TrimSpace(r.FormValue("link"))
	edition := strings.TrimSpace(r.FormValue("edition"))

	if s.imports == nil || link == "" {
		redirect(w, r, "/imports?tab=add", "", "flash.needLink")
		return
	}

	chapters, ok := chapterRange(r)
	if !ok {
		redirect(w, r, "/imports", "", "flash.badChapterRange")
		return
	}
	chapters.EditionID = edition

	if !s.imports.Start(s.background, link, chapters) {
		redirect(w, r, "/imports", "flash.importAlreadyRunning", "")
		return
	}
	redirect(w, r, "/imports", "flash.importStarted", "")
}

// handleImportRefresh checks one imported book for newly published chapters.
func (s *Server) handleImportRefresh(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}

	if err := s.imports.StartRefresh(s.background, r.PathValue("id")); err != nil {
		redirect(w, r, "/imports", "flash.importAlreadyRunning", "")
		return
	}
	redirect(w, r, "/imports", "flash.checkingForChapters", "")
}

func (s *Server) handleImportRange(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}
	chapters, ok := chapterRange(r)
	if !ok {
		redirect(w, r, "/imports", "", "flash.badChapterRange")
		return
	}
	if err := s.imports.StartRange(s.background, r.PathValue("id"), chapters.FromChapter, chapters.ToChapter); err != nil {
		redirect(w, r, "/imports", "flash.importAlreadyRunning", "")
		return
	}
	redirect(w, r, "/imports", "flash.rangeChanged", "")
}

func (s *Server) handleImportRebuild(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}

	if err := s.imports.StartRebuild(s.background, r.PathValue("id")); err != nil {
		redirect(w, r, "/imports", "flash.importAlreadyRunning", "")
		return
	}
	redirect(w, r, "/imports", "flash.rebuilding", "")
}

func (s *Server) handleImportRedownload(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}

	if err := s.imports.StartRedownload(s.background, r.PathValue("id")); err != nil {
		redirect(w, r, "/imports", "flash.importAlreadyRunning", "")
		return
	}
	redirect(w, r, "/imports", "flash.redownloading", "")
}

func (s *Server) renderImports(w http.ResponseWriter, r *http.Request,
	chapters webimport.ImportOptions, link string, editions []webimport.Edition, flash, errMsg string) {

	tab := importsTab(r)
	if editions != nil || errMsg != "" || r.Method == http.MethodPost {
		tab = importsAdd
	}
	data := importsData{
		Tab: tab, Link: link, From: chapters.FromChapter, To: chapters.ToChapter,
		Editions: editions, Enabled: s.imports != nil,
	}
	data.Live = "/imports"
	if q := r.URL.Query(); q.Get("tab") != "" || q.Get("page") != "" {
		live := url.Values{}
		for _, k := range []string{"tab", "page"} {
			if v := q.Get(k); v != "" {
				live.Set(k, v)
			}
		}
		data.Live += "?" + live.Encode()
	}
	if s.imports != nil {
		data.HasToken = s.imports.HasToken()
		s.fillLiveImports(r.Context(), &data)
		if tab == importsHistory {
			data.History, data.Pager = paginate(r, data.History)
		} else {
			data.Imported, data.Pager = paginate(r, data.Imported)
		}
	}

	s.render(w, r, "imports.gohtml", page{
		Title: T(langOf(r), "imports.title"), Nav: importsNav(tab),
		Flash: flash, Error: errMsg, Data: data,
	})
}

func (s *Server) fillLiveImports(ctx context.Context, data *importsData) {
	data.Running = s.imports.Running()
	data.Busy = s.imports.Busy()
	data.Translator = s.imports.Translator()
	data.Pending = s.imports.PendingTranslations(ctx)
	if imported, err := s.imports.List(ctx); err == nil {
		data.Imported = imported
		withTracked(data.Running, imported)
	}
	if data.Tab == importsTranslating || data.Tab == importsWeb {
		data.Imported, data.Running = splitByTranslation(data.Imported, data.Running, data.Tab == importsTranslating)
	}
	if history, err := s.imports.Events(ctx, importHistoryShown); err == nil {
		data.History = history
	}
}

func withTracked(running []webimport.Status, imported []webimport.Imported) {
	tracked := map[string]webimport.Imported{}
	for _, it := range imported {
		tracked[it.URL+"#"+it.EditionID] = it
	}
	for i, st := range running {
		it := tracked[st.URL+"#"+st.EditionID]
		if st.Title == "" {
			running[i].Title = it.Title
		}
		running[i].Pausing = it.Paused
		p := it.Translation
		if p == nil {
			continue
		}
		if st.Finished && st.Err == "" && !it.Paused && (p.Next != 0 || p.Queued > 0) {
			running[i].Finished, running[i].Translating = false, true
		}
		if st.Phase != "" || running[i].Translating {
			running[i].Chapters, running[i].Translated, running[i].Again = p.Total, p.Translated, p.Queued
		}
	}
}

type inWork struct {
	Running []webimport.Status
	Voicing *webimport.VoiceProgress
	Queue   []queueRow
}

func (s *Server) inWork(ctx context.Context) *inWork {
	w := &inWork{Running: s.imports.Running(), Voicing: s.imports.Voicing()}
	if imported, err := s.imports.List(ctx); err == nil {
		withTracked(w.Running, imported)
	}
	queue, err := s.imports.Queue(ctx)
	if err != nil {
		slog.Warn("listing the video card queue", "err", err)
	}
	for _, e := range queue {
		row := queueRow{QueueEntry: e}
		if e.Kind == webimport.QueueVoice {
			row.Now = w.Voicing != nil && w.Voicing.BookID == e.Voice.BookID
		} else {
			it := e.Book
			row.Left = it.Translation.Total - it.Translation.Translated
			for _, st := range w.Running {
				row.Now = row.Now || (st.URL == it.URL && st.EditionID == it.EditionID && !st.Finished && !st.Translating)
			}
		}
		w.Queue = append(w.Queue, row)
	}
	return w
}

func (s *Server) handleInWork(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	p := s.pageFor(r, "in-work", page{})
	p.InWork = s.inWork(r.Context())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "in-work", p); err != nil {
		slog.Error("rendering the in-work block", "err", err)
	}
}

func splitByTranslation(imported []webimport.Imported, running []webimport.Status, translating bool) ([]webimport.Imported, []webimport.Status) {
	isTranslation := map[string]bool{}
	var keptImported []webimport.Imported
	for _, it := range imported {
		isTranslation[it.URL+"#"+it.EditionID] = it.Translation != nil
		if (it.Translation != nil) == translating {
			keptImported = append(keptImported, it)
		}
	}
	var keptRunning []webimport.Status
	for _, st := range running {
		translation, known := isTranslation[st.URL+"#"+st.EditionID]
		if !known {
			translation = st.Phase != ""
		}
		if translation == translating {
			keptRunning = append(keptRunning, st)
		}
	}
	return keptImported, keptRunning
}

func (s *Server) handleQueueMove(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}
	up := r.PathValue("dir") == "up"
	if !up && r.PathValue("dir") != "down" {
		http.NotFound(w, r)
		return
	}
	if err := s.imports.MoveInQueue(r.Context(), r.PathValue("kind"), r.PathValue("id"), up); err != nil {
		redirect(w, r, "/imports", "", err.Error())
		return
	}
	redirect(w, r, "/imports", "", "")
}

// handleImportToken stores the site access token.
//
// Some titles answer 404 to anyone not signed in, exactly as a book that never
// existed does, so without this a perfectly good link looks broken. The token is
// the site's own, copied from a browser already signed in; nothing here signs in
// for anyone and no password is ever handled.
func (s *Server) handleImportToken(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}

	token := strings.TrimSpace(r.FormValue("token"))
	if err := s.imports.SetToken(r.Context(), token); err != nil {
		redirect(w, r, "/imports", "", err.Error())
		return
	}
	if token == "" {
		redirect(w, r, "/imports", "flash.tokenCleared", "")
		return
	}
	redirect(w, r, "/imports", "flash.tokenSaved", "")
}

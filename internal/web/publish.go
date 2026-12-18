package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fess932/ntranslate/source"

	"github.com/fess932/kobibri/internal/httpx"
	"github.com/fess932/kobibri/internal/store"
	"github.com/fess932/kobibri/internal/webimport"
)

type publishData struct {
	Pager    pager
	Pub      *webimport.Publication
	Genres   []genreName
	Info     string
	Chapters string
	Voice    webimport.VoiceState
	OwnCover bool
}

type genreName struct {
	Original string
	Russian  string
}

var russianGenre = map[string]string{
	"action":          "Боевик",
	"adult":           "18+",
	"adventure":       "Приключения",
	"comedy":          "Комедия",
	"drama":           "Драма",
	"ecchi":           "Этти",
	"fantasy":         "Фэнтези",
	"game":            "Игра",
	"gender bender":   "Смена пола",
	"harem":           "Гарем",
	"historical":      "История",
	"horror":          "Ужасы",
	"isekai":          "Исекай",
	"josei":           "Дзёсэй",
	"litrpg":          "ЛитРПГ",
	"martial arts":    "Боевые искусства",
	"mature":          "18+",
	"mecha":           "Меха",
	"mystery":         "Детектив",
	"psychological":   "Психология",
	"reincarnation":   "Реинкарнация",
	"romance":         "Романтика",
	"school life":     "Школа",
	"sci-fi":          "Научная фантастика",
	"seinen":          "Сэйнэн",
	"shoujo":          "Сёдзё",
	"shounen":         "Сёнэн",
	"slice of life":   "Повседневность",
	"sports":          "Спорт",
	"supernatural":    "Сверхъестественное",
	"system":          "Система",
	"tragedy":         "Трагедия",
	"wuxia":           "Уся",
	"xianxia":         "Сянься",
	"xuanhuan":        "Сюаньхуань",
	"urban life":      "Городская жизнь",
	"virtual reality": "Виртуальная реальность",
}

func genreNames(genres []string) []genreName {
	out := make([]genreName, 0, len(genres))
	for _, g := range genres {
		out = append(out, genreName{Original: g, Russian: russianGenre[strings.ToLower(strings.TrimSpace(g))]})
	}
	return out
}

func publicationInfo(lang Lang, p *webimport.Publication, genres []genreName) string {
	var b strings.Builder
	line := func(key, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", T(lang, key), value)
		}
	}
	line("publish.titleRu", p.Title)
	line("publish.original", p.OriginalTitle)
	line("publish.author", strings.Join(p.Authors, ", "))
	var names []string
	for _, g := range genres {
		if g.Russian != "" {
			names = append(names, g.Russian+" ("+g.Original+")")
		} else {
			names = append(names, g.Original)
		}
	}
	line("publish.genres", strings.Join(names, ", "))
	line("publish.source", p.URL)
	if p.Description != "" {
		fmt.Fprintf(&b, "\n%s:\n%s\n", T(lang, "publish.description"), p.Description)
	}
	return b.String()
}

func (s *Server) publication(w http.ResponseWriter, r *http.Request) (*webimport.Publication, bool) {
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return nil, false
	}
	pub, err := s.imports.Publication(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, webimport.ErrNotImported):
		http.NotFound(w, r)
		return nil, false
	case errors.Is(err, webimport.ErrNotTranslation):
		redirect(w, r, "/imports", "", "flash.notATranslation")
		return nil, false
	case err != nil:
		s.fail(w, r, err)
		return nil, false
	}
	return pub, true
}

func (s *Server) handlePublish(w http.ResponseWriter, r *http.Request) {
	pub, ok := s.publication(w, r)
	if !ok {
		return
	}
	lang := langOf(r)
	genres := genreNames(pub.Genres)
	var pg pager
	pub.Chapters, pg = paginate(r, pub.Chapters)
	voice, err := s.imports.VoiceState(r.Context(), pub.BookID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_, ownCover := s.imports.CoverState(r.Context(), pub.BookID)
	s.render(w, r, "publish.gohtml", page{
		Title: T(lang, "publish.title") + " · " + pub.Title, Nav: "imports",
		Data: publishData{
			Pager: pg, Pub: pub, Genres: genres, Info: publicationInfo(lang, pub, genres), Voice: voice, OwnCover: ownCover,
			Chapters: s.publicBase(r) + "/imports/" + pub.BookID + "/publish/" +
				newReadPass(pub.BookID, userFrom(r.Context()).ID, time.Now()) + "/chapters.json",
		},
	})
}

func (s *Server) handlePublishDetails(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	back := "/imports/" + id + "/publish"
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}
	var authors []string
	if r.FormValue("reset") != "1" {
		for _, a := range strings.Split(r.FormValue("authors"), ",") {
			if a = strings.TrimSpace(a); a != "" {
				authors = append(authors, a)
			}
		}
	}
	title, description := strings.TrimSpace(r.FormValue("title")), strings.TrimSpace(strings.ReplaceAll(r.FormValue("description"), "\r\n", "\n"))
	if r.FormValue("reset") == "1" {
		title, description = "", ""
	}
	if err := s.imports.SetDetails(r.Context(), id, title, description, authors); err != nil {
		redirect(w, r, back, "", "flash.detailsFailed")
		return
	}
	if err := s.imports.StartRebuild(s.background, id); err != nil {
		redirect(w, r, back, "flash.detailsLater", "")
		return
	}
	redirect(w, r, back, "flash.detailsSaved", "")
}

func (s *Server) handlePublishZip(w http.ResponseWriter, r *http.Request) {
	pub, ok := s.publication(w, r)
	if !ok {
		return
	}
	info := publicationInfo(langOf(r), pub, genreNames(pub.Genres))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", httpx.ContentDisposition(pub.Title+".zip"))
	if err := s.imports.WriteChapters(r.Context(), pub.BookID, info, w); err != nil && r.Context().Err() == nil {
		slog.Error("writing the chapters of a translation", "book", pub.BookID, "err", err)
	}
}

func (s *Server) handleRetranslate(w http.ResponseWriter, r *http.Request) {
	back := "/imports/" + r.PathValue("id") + "/publish"
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch err := s.imports.Retranslate(r.Context(), r.PathValue("id"), index); {
	case errors.Is(err, webimport.ErrNotImported), errors.Is(err, webimport.ErrNoSuchChapter),
		errors.Is(err, source.ErrNotTranslated):
		http.NotFound(w, r)
	case errors.Is(err, webimport.ErrNotTranslation):
		redirect(w, r, back, "", "flash.notATranslation")
	case err != nil:
		s.fail(w, r, err)
	default:
		redirect(w, r, back, "flash.retranslateQueued", "")
	}
}

const ranobelibOrigin = "https://ranobelib.me"

type siteChapter struct {
	Index  int       `json:"index"`
	Volume string    `json:"volume"`
	Number string    `json:"number"`
	Name   string    `json:"name"`
	Done   bool      `json:"done"`
	Queued bool      `json:"queued"`
	Doc    *editNode `json:"doc,omitempty"`
}

type editNode struct {
	Type    string         `json:"type"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Text    string         `json:"text,omitempty"`
	Content []editNode     `json:"content,omitempty"`
}

func editorDoc(heading string, paragraphs []string) *editNode {
	doc := &editNode{Type: "doc", Content: []editNode{}}
	if heading = strings.TrimSpace(heading); heading != "" {
		doc.Content = append(doc.Content, editNode{Type: "heading", Attrs: map[string]any{"level": 2, "textAlign": "center"}, Content: []editNode{{Type: "text", Text: heading}}})
	}
	for _, p := range paragraphs {
		para := editNode{Type: "paragraph"}
		for i, line := range strings.Split(p, "\n") {
			if i > 0 {
				para.Content = append(para.Content, editNode{Type: "hardBreak"})
			}
			if line = strings.TrimSpace(line); line != "" {
				para.Content = append(para.Content, editNode{Type: "text", Text: line})
			}
		}
		doc.Content = append(doc.Content, para)
	}
	return doc
}

var leadingNumber = regexp.MustCompile(`(?i)^\s*(?:глава\s*0*(\d+)\s*[-—–.:]?|0*(\d+)\s*[-—–.:])\s*`)

func withoutNumber(name, number string) string {
	if m := leadingNumber.FindStringSubmatch(name); m != nil && m[1]+m[2] == strings.TrimLeft(number, "0") && len(m[0]) < len(name) {
		return name[len(m[0]):]
	}
	return name
}

func siteHeading(number string, index int) (string, string) {
	if number == "" {
		number = strconv.Itoa(index)
	}
	return number, "Глава " + number
}

func volumeOrFirst(v string) string {
	if v == "" {
		return "1"
	}
	return v
}

func (s *Server) chaptersPassOK(w http.ResponseWriter, r *http.Request) bool {
	userID, ok := readPassUser(r.PathValue("pass"), r.PathValue("id"), time.Now())
	if ok && s.imports != nil {
		user, err := store.GetUser(r.Context(), s.store.Reader(), userID)
		ok = err == nil && !user.Disabled
	}
	if !ok || s.imports == nil {
		http.NotFound(w, r)
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", ranobelibOrigin)
	w.Header().Set("Cache-Control", "no-store")
	return true
}

func (s *Server) publishFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, webimport.ErrNotImported) || errors.Is(err, webimport.ErrNotTranslation) {
		http.NotFound(w, r)
		return
	}
	slog.Error("serving chapters for a site", "book", r.PathValue("id"), "err", err)
	http.Error(w, "", http.StatusInternalServerError)
}

func (s *Server) handleSiteChapters(w http.ResponseWriter, r *http.Request) {
	if !s.chaptersPassOK(w, r) {
		return
	}
	pub, err := s.imports.Publication(r.Context(), r.PathValue("id"))
	if err != nil {
		s.publishFailed(w, r, err)
		return
	}
	out := make([]siteChapter, 0, len(pub.Chapters))
	for _, ch := range pub.Chapters {
		number, name := siteHeading(ch.Number, ch.Index)
		out = append(out, siteChapter{
			Index: ch.Index, Volume: volumeOrFirst(ch.Volume), Number: number,
			Name: name, Done: ch.Done, Queued: ch.Queued,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (s *Server) handleSiteChapter(w http.ResponseWriter, r *http.Request) {
	if !s.chaptersPassOK(w, r) {
		return
	}
	index, err := strconv.Atoi(strings.TrimSuffix(r.PathValue("file"), ".json"))
	if err != nil || !strings.HasSuffix(r.PathValue("file"), ".json") {
		http.NotFound(w, r)
		return
	}
	bookID := r.PathValue("id")
	pub, err := s.imports.Publication(r.Context(), bookID)
	if err != nil {
		s.publishFailed(w, r, err)
		return
	}
	texts, err := s.imports.ChapterTexts(r.Context(), bookID, index, index)
	if err != nil {
		s.publishFailed(w, r, err)
		return
	}
	if len(texts) == 0 {
		http.NotFound(w, r)
		return
	}
	t := texts[0]
	number, name := siteHeading(t.Number, t.Index)
	ch := siteChapter{
		Index: t.Index, Volume: volumeOrFirst(t.Volume), Number: number, Name: name,
		Done: true, Doc: editorDoc(withoutNumber(t.Name, number), t.Paragraphs),
	}
	for _, c := range pub.Chapters {
		if c.Index == index {
			ch.Queued = c.Queued
		}
	}
	httpx.WriteJSON(w, http.StatusOK, ch)
}

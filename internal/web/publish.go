package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/fess932/ntranslate/source"

	"github.com/fess932/kobibri/internal/httpx"
	"github.com/fess932/kobibri/internal/webimport"
)

type publishData struct {
	Pub    *webimport.Publication
	Genres []genreName
	Info   string
	Ranobe ranobeData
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
	s.render(w, r, "publish.gohtml", page{
		Title: T(lang, "publish.title") + " · " + pub.Title, Nav: "imports",
		Data: publishData{Pub: pub, Genres: genres, Info: publicationInfo(lang, pub, genres), Ranobe: s.ranobeData(r.Context(), pub.BookID)},
	})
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

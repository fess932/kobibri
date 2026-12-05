package web

import (
	"html/template"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fess932/ntranslate/source"

	"github.com/fess932/kobibri/internal/store"
	"github.com/fess932/kobibri/internal/webimport"
)

func TestImportsPageShowsTranslationAsItGoes(t *testing.T) {
	tmpl := mustTemplates(t)
	data := importsData{
		Enabled: true,
		Running: []webimport.Status{{
			URL: "https://freewebnovel.com/novel/x", Title: "Флоридский мужик",
			Phase: "translate", PhaseSince: time.Now().Add(-47 * time.Second),
			Chapter: 2, Chapters: 220, Translated: 1, Piece: 2, Pieces: 3, Attempt: 2,
			PerChapter: 130 * time.Second,
		}, {
			URL: "https://freewebnovel.com/novel/y", Finished: true,
			Err: "x", ErrKind: "siteBlocked",
		}},
		Busy: true,
		Imported: []webimport.Imported{{
			BookID: "b1", Title: "Флоридский мужик", URL: "https://freewebnovel.com/novel/x",
			ChaptersDone: 1, ChaptersTotal: 1, FromChapter: 50,
			Translation: &source.Progress{Translated: 1, Total: 220, Next: 2},
			UpdatedAt:   store.FormatTime(time.Now().Add(-5 * time.Minute)),
		}},
	}
	var b strings.Builder
	if err := tmpl.ExecuteTemplate(&b, "imports.gohtml", page{Lang: LangRU, Data: data, User: &store.User{IsAdmin: true}}); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, want := range []string{
		"глава 2 / 220", "перевожу", "кусок 2 / 3", "попытка 2", "47 с",
		"переведено 1 / 220 (0%)", "≈ 2 мин на главу", "до конца ≈ 7 ч 54 мин",
		"Сайт не пустил браузер", "с главы 50", "Главы…", "/imports/b1/range", "5 мин назад",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(` id="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		if seen[m[1]] {
			t.Errorf("two elements share the id %q; a morph would mix them up", m[1])
		}
		seen[m[1]] = true
	}
	for _, want := range []string{`hx-sse:connect="/imports/stream"`, `hx-target="#imports-live"`, `hx-swap="outerMorph"`} {
		if !strings.Contains(html, want) {
			t.Errorf("the page does not follow the stream: lacks %s", want)
		}
	}
	if !seen["imports-live"] || !strings.Contains(html, `id="imp-0-actions" hx-morph-skip`) {
		t.Error("the live block or the frozen row actions are missing")
	}
}

func mustTemplates(t *testing.T) *template.Template {
	t.Helper()
	tmpl, err := template.New("").Funcs(templateFuncs()).ParseFS(assets, "templates/*.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func TestTheLiveBlockRendersOnItsOwnAndTravelsAsOneEvent(t *testing.T) {
	tmpl := mustTemplates(t)
	var b strings.Builder
	data := importsData{Enabled: true, Busy: true, Running: []webimport.Status{{URL: "https://example.test/x", Title: "Книга"}}}
	if err := tmpl.ExecuteTemplate(&b, "imports-live", page{Lang: LangRU, Data: data}); err != nil {
		t.Fatal(err)
	}
	block := b.String()
	if !strings.HasPrefix(strings.TrimSpace(block), `<div id="imports-live">`) || strings.Contains(block, "<html") {
		t.Fatalf("the live block is not a bare fragment:\n%s", block)
	}
	if strings.Contains(block, "http-equiv") {
		t.Fatal("a meta refresh in a swapped fragment becomes live and reloads the whole page")
	}
	rec := httptest.NewRecorder()
	if err := writeEvent(rec, []byte("<p>a</p>\r\n<p>b</p>\n")); err != nil {
		t.Fatal(err)
	}
	if got, want := rec.Body.String(), "data: <p>a</p>\ndata: <p>b</p>\n\n"; got != want {
		t.Fatalf("event %q, want %q", got, want)
	}
}

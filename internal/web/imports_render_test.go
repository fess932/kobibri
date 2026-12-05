package web

import (
	"html/template"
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
	for _, m := range regexp.MustCompile(`id="([^"]+)" data-live`).FindAllStringSubmatch(html, -1) {
		if seen[m[1]] {
			t.Errorf("two parts that update in place share the id %q", m[1])
		}
		seen[m[1]] = true
	}
	for _, id := range []string{"imports-running", "imports-refresh", "imp-0-chapters"} {
		if !seen[id] {
			t.Errorf("%q does not update in place", id)
		}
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

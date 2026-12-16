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
		Busy: true,
		Imported: []webimport.Imported{{
			BookID: "b1", Title: "Флоридский мужик", URL: "https://freewebnovel.com/novel/x",
			ChaptersDone: 1, ChaptersTotal: 1, FromChapter: 50,
			Translation: &source.Progress{Translated: 1, Total: 220, Next: 2},
			UpdatedAt:   store.FormatTime(time.Now().Add(-5 * time.Minute)),
		}},
	}
	var b strings.Builder
	voicing := &webimport.VoiceProgress{BookID: "b1", Title: "Флоридский мужик", Chapter: 12, Voiced: 11, Chapters: 220,
		Phase: "voicing", Part: 3, Parts: 9, Since: time.Now(), PerChapter: 14 * time.Minute}
	work := &inWork{Running: data.Running, Voicing: voicing}
	if err := tmpl.ExecuteTemplate(&b, "imports.gohtml", page{Lang: LangRU, Nav: "imports", Data: data, User: &store.User{IsAdmin: true}, InWork: work}); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, want := range []string{
		"глава 2 / 220", "перевожу", "кусок 2 / 3", "попытка 2", "47 с",
		"переведено 1 / 220 (0%)", "≈ 2 мин на главу", "до конца ≈ 7 ч 54 мин",
		"Сайт не пустил браузер", "с главы 50",
		"глава 12", "озвучиваю", "кусок 3 / 9", "озвучено 11 / 220 (5%)", "≈ 14 мин на главу", "/imports/b1/publish", "Главы…", "/imports/b1/range", "5 мин назад",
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
	for _, want := range []string{`hx-get="/imports"`, `hx-trigger="imports from:body"`, `hx-select="#imports-live"`, `hx-swap="outerMorph"`, `data-since`, `data-ago`} {
		if !strings.Contains(html, want) {
			t.Errorf("the imports block does not follow its events: lacks %s", want)
		}
	}
	if strings.Index(html, `id="in-work"`) > strings.Index(html, `class="subnav"`) {
		t.Error("the in-progress block is not above the tabs")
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

func TestTheLiveBlockIsABareFragment(t *testing.T) {
	tmpl := mustTemplates(t)
	var b strings.Builder
	data := importsData{Enabled: true, Busy: true, Running: []webimport.Status{{URL: "https://example.test/x", Title: "Книга"}}}
	if err := tmpl.ExecuteTemplate(&b, "imports-live", page{Lang: LangRU, Data: data}); err != nil {
		t.Fatal(err)
	}
	block := b.String()
	if !strings.HasPrefix(strings.TrimSpace(block), `<div id="imports-live" `) || strings.Contains(block, "<html") {
		t.Fatalf("the live block is not a bare fragment:\n%s", block)
	}
	if strings.Contains(block, "http-equiv") {
		t.Fatal("a meta refresh in a swapped fragment becomes live and reloads the whole page")
	}
}

func TestThePublishPageRenders(t *testing.T) {
	tmpl := mustTemplates(t)
	pub := &webimport.Publication{
		BookID: "b1", Title: "Человек из Флориды", OriginalTitle: "Florida Man", Authors: []string{"A", "B"},
		Genres: []string{"Action", "Weird"}, Description: "Первый.\n\nВторой.",
		Chapters: []webimport.PublishedChapter{{Index: 1, Title: "Глава 1", Done: true}, {Index: 2, Title: "Глава 2", Done: true, Queued: true}, {Index: 3, Title: "Глава 3"}},
		Queued:   1,
	}
	genres := genreNames(pub.Genres)
	data := publishData{Pub: pub, Genres: genres, Info: publicationInfo(LangRU, pub, genres)}
	var b strings.Builder
	if err := tmpl.ExecuteTemplate(&b, "publish.gohtml", page{Lang: LangRU, CSRF: "tok", User: &store.User{}, Data: data}); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, want := range []string{"Боевик · Action", "/imports/b1/chapters/1/retranslate", "/imports/b1/publish/chapters.zip", "Florida Man", "A, B"} {
		if !strings.Contains(html, want) {
			t.Errorf("publish page lacks %q", want)
		}
	}
	if strings.Contains(html, "/chapters/2/retranslate") || strings.Contains(html, "/chapters/3/retranslate") {
		t.Error("a queued or untranslated chapter offers to translate again")
	}
	if !strings.Contains(data.Info, "Жанры оригинала: Боевик (Action), Weird") {
		t.Errorf("info.txt:\n%s", data.Info)
	}
}

func TestNothingInWorkShowsNoCard(t *testing.T) {
	tmpl := mustTemplates(t)
	var b strings.Builder
	if err := tmpl.ExecuteTemplate(&b, "in-work", page{Lang: LangRU, InWork: &inWork{}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "<section") || !strings.Contains(b.String(), `id="in-work"`) {
		t.Errorf("an idle in-work block:\n%s", b.String())
	}
}

func TestARetranslationSaysSoInsteadOfDownloading(t *testing.T) {
	tmpl := mustTemplates(t)
	var b strings.Builder
	work := &inWork{Running: []webimport.Status{{
		URL: "https://example.test/x", Title: "Книга", Phase: "save", Chapter: 1, Chapters: 220, Translated: 220, Again: 175,
	}}}
	if err := tmpl.ExecuteTemplate(&b, "in-work", page{Lang: LangRU, InWork: work}); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	if !strings.Contains(html, "заново в очереди: 175") || !strings.Contains(html, "Переводится заново") || strings.Contains(html, ">Скачивается<") {
		t.Errorf("a retranslation is shown as:\n%s", html)
	}
}

func TestTheTranslationQueueListsBooksInOrderWithMoves(t *testing.T) {
	tmpl := mustTemplates(t)
	var b strings.Builder
	row := func(id, title string, p source.Progress, now bool) queueRow {
		return queueRow{QueueEntry: webimport.QueueEntry{Kind: webimport.QueueTranslate, Book: webimport.Imported{BookID: id, Title: title, Translation: &p}}, Left: p.Total - p.Translated, Now: now}
	}
	work := &inWork{Queue: []queueRow{
		row("b1", "Человек из Флориды", source.Progress{Translated: 220, Total: 220, Next: 4, Queued: 174}, true),
		row("b2", "Волшебник", source.Progress{Translated: 31, Total: 389, Next: 32}, false),
		{QueueEntry: webimport.QueueEntry{Kind: webimport.QueueVoice, Voice: webimport.VoiceQueued{BookID: "b1", Title: "Человек из Флориды", Asked: "1, 5", Left: 218}}},
	}}
	if err := tmpl.ExecuteTemplate(&b, "in-work", page{Lang: LangRU, CSRF: "tok", InWork: work}); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	first, second := strings.Index(html, "Человек из Флориды"), strings.Index(html, "Волшебник")
	if first < 0 || second < first || !strings.Contains(html, "Очередь видеокарты") {
		t.Fatalf("queue order wrong:\n%s", html)
	}
	for _, want := range []string{"/imports/b1/queue/translate/down", "/imports/b2/queue/translate/up", "/imports/b1/queue/voice/up", "заново в очереди: 174", "осталось перевести: 358", ">сейчас<", "заказаны главы: 1, 5", "осталось озвучить: 218", "/imports/b1/publish"} {
		if !strings.Contains(html, want) {
			t.Errorf("queue lacks %q", want)
		}
	}
	up := html[strings.Index(html, "/imports/b1/queue/translate/up"):]
	if !strings.Contains(up[:strings.Index(up, "</button>")], "disabled") {
		t.Error("the top book can be moved up")
	}
	if strings.Count(html, ">сейчас<") != 1 {
		t.Error("more than one book is marked as running")
	}
}

func TestAWiderRangeTurnsDoneIntoTranslating(t *testing.T) {
	tmpl := mustTemplates(t)
	running := []webimport.Status{{URL: "https://example.test/x", Title: "Книга", Done: 40, Total: 40, Finished: true}}
	withTracked(running, []webimport.Imported{{
		URL: "https://example.test/x", Translation: &source.Progress{Total: 202, Translated: 40, Next: 41},
	}})
	var b strings.Builder
	if err := tmpl.ExecuteTemplate(&b, "in-work", page{Lang: LangRU, InWork: &inWork{Running: running}}); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, want := range []string{"переведено 40 / 202 (19%)", "осталось перевести: 162", "Переводится"} {
		if !strings.Contains(html, want) {
			t.Errorf("in-work lacks %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "Готово") {
		t.Errorf("a book with chapters left says done:\n%s", html)
	}
}

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEditorDocKeepsParagraphsAndLineBreaks(t *testing.T) {
	got, _ := json.Marshal(editorDoc([]string{"Первый абзац.", "строка\nвторая", "<b>не разметка</b>"}))
	want := `{"type":"doc","content":[` +
		`{"type":"paragraph","content":[{"type":"text","text":"Первый абзац."}]},` +
		`{"type":"paragraph","content":[{"type":"text","text":"строка"},{"type":"hardBreak"},{"type":"text","text":"вторая"}]},` +
		`{"type":"paragraph","content":[{"type":"text","text":"\u003cb\u003eне разметка\u003c/b\u003e"}]}]}`
	if string(got) != want {
		t.Fatalf("doc\n got %s\nwant %s", got, want)
	}
}

func TestSiteHeadingAlwaysNamesTheChapter(t *testing.T) {
	if n, h := siteHeading("5", " Человек из Флориды ", 9); n != "5" || h != "Глава 5. Человек из Флориды" {
		t.Fatalf("got %q %q", n, h)
	}
	if _, h := siteHeading("30", strings.Repeat("слово ", 40), 30); len([]rune(h)) > 160 || !strings.HasPrefix(h, "Глава 30. слово") || !strings.HasSuffix(h, "слово…") {
		t.Errorf("a long heading is not cut to the site's 160 characters: %d %q", len([]rune(h)), h)
	}
	if n, h := siteHeading("", "", 7); n != "7" || h != "Глава 7" {
		t.Fatalf("got %q %q", n, h)
	}
}

func TestSiteChaptersNeedAPassForThatBook(t *testing.T) {
	s := &Server{}
	for _, pass := range []string{"not-a-pass", newReadPass("other-book", 1, time.Now())} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.SetPathValue("id", "some-book")
		r.SetPathValue("pass", pass)
		r.SetPathValue("file", "1.json")
		for _, h := range []http.HandlerFunc{s.handleSiteChapters, s.handleSiteChapter} {
			rec := httptest.NewRecorder()
			h(rec, r)
			if rec.Code != http.StatusNotFound || rec.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Errorf("pass %q: status %d, cors %q", pass, rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
			}
		}
	}
}

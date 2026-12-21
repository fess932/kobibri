package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/fess932/kobibri/internal/store"
)

func TestEditorDocKeepsParagraphsAndLineBreaks(t *testing.T) {
	got, _ := json.Marshal(editorDoc(" Человек из Флориды ", []string{"Первый абзац.", "строка\nвторая", "<b>не разметка</b>"}))
	want := `{"type":"doc","content":[` +
		`{"type":"heading","attrs":{"level":2,"textAlign":"center"},"content":[{"type":"text","text":"Человек из Флориды"}]},` +
		`{"type":"paragraph","content":[{"type":"text","text":"Первый абзац."}]},` +
		`{"type":"paragraph","content":[{"type":"text","text":"строка"},{"type":"hardBreak"},{"type":"text","text":"вторая"}]},` +
		`{"type":"paragraph","content":[{"type":"text","text":"\u003cb\u003eне разметка\u003c/b\u003e"}]}]}`
	if string(got) != want {
		t.Fatalf("doc\n got %s\nwant %s", got, want)
	}
}

func TestTheHeadingDropsTheNumberTheNameRepeats(t *testing.T) {
	for name, want := range map[string]string{
		"001-Чэнь Ю": "Чэнь Ю", "010 — Успех": "Успех", "12. Двенадцать": "12. Двенадцать", "Без номера": "Без номера",
		"Глава 1: Гамма-всплеск": "Гамма-всплеск", "глава 1 Гамма": "Гамма", "Глава 12: Чужая": "Глава 12: Чужая", "Глава 1": "Глава 1",
	} {
		number := "1"
		if want == "Успех" {
			number = "10"
		}
		if got := withoutNumber(name, number); got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}

func TestSiteTitleIsTheNumberOnly(t *testing.T) {
	if n, h := siteHeading("5", 9); n != "5" || h != "Глава 5" {
		t.Fatalf("got %q %q", n, h)
	}
	if n, h := siteHeading("", 7); n != "7" || h != "Глава 7" {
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

func TestAPassOutlivesARestart(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := loadReadPassKey(ctx, st); err != nil {
		t.Fatal(err)
	}
	pass := newReadPass("book", 1, time.Now())
	readSecret = []byte("a key the next process would make on its own......")
	if err := loadReadPassKey(ctx, st); err != nil {
		t.Fatal(err)
	}
	if _, ok := readPassUser(pass, "book", time.Now()); !ok {
		t.Fatal("a pass made before the restart is refused after it")
	}
}

package ranobelib

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSlugOf(t *testing.T) {
	for link, want := range map[string]string{
		"https://ranobelib.me/ru/book/282563--florida-man-in-magus-world-wn/add-chapter": "282563--florida-man-in-magus-world-wn",
		"https://ranobelib.me/ru/book/282563--florida-man?section=chapters":              "282563--florida-man",
		" 282563--florida-man ": "282563--florida-man",
	} {
		if got, ok := SlugOf(link); !ok || got != want {
			t.Errorf("SlugOf(%q) = %q, %v", link, got, ok)
		}
	}
	if _, ok := SlugOf("https://freewebnovel.com/novel/x"); ok {
		t.Error("a link to another site was taken")
	}
}

func TestCreateSendsWhatTheSiteEditorSends(t *testing.T) {
	var got map[string]any
	var headers http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chapters" {
			http.NotFound(w, r)
			return
		}
		headers = r.Header.Clone()
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"data":{"id":1}}`))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, Token: "tok"}
	err := c.Create(context.Background(), 282563, Chapter{Volume: "1", Number: "2", Name: "Имя",
		Paragraphs: []string{"Первый.", "[Окно]\nстрока два"}})
	if err != nil {
		t.Fatal(err)
	}
	if headers.Get("Authorization") != "Bearer tok" || headers.Get("Site-Id") != "3" {
		t.Errorf("headers %v", headers)
	}
	if got["manga_id"] != float64(282563) || got["number"] != "2" || got["volume"] != "1" || got["name"] != "Имя" {
		t.Errorf("body %v", got)
	}
	raw, _ := json.Marshal(got["content"])
	want := `{"content":[{"content":[{"text":"Первый.","type":"text"}],"type":"paragraph"},{"content":[{"text":"[Окно]","type":"text"},{"type":"hardBreak"},{"text":"строка два","type":"text"}],"type":"paragraph"}],"type":"doc"}`
	if string(raw) != want {
		t.Errorf("content\n got %s\nwant %s", raw, want)
	}
}

func TestRefusedTokenAndThrottleAreTold(t *testing.T) {
	code := http.StatusUnauthorized
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, Token: "old"}
	if _, err := c.Chapters(context.Background(), "1--x"); !errors.Is(err, ErrToken) {
		t.Errorf("401: %v", err)
	}
	code = http.StatusTooManyRequests
	if err := c.Create(context.Background(), 1, Chapter{}); !errors.Is(err, ErrThrottle) {
		t.Errorf("429: %v", err)
	}
	code = http.StatusUnprocessableEntity
	if err := c.Create(context.Background(), 1, Chapter{}); err == nil {
		t.Error("422 passed as success")
	}
}

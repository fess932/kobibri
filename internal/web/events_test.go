package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestASuccessfulActionIsAnnouncedToItsSection(t *testing.T) {
	s := &Server{events: newHub()}
	topics, stop := s.events.subscribe()
	defer stop()
	h := s.publishMutations(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sources/1/delete" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusSeeOther)
	}))

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/imports/b1/range", nil))
	got := map[string]bool{}
	for len(got) < 2 {
		select {
		case topic := <-topics:
			got[topic] = true
		case <-time.After(time.Second):
			t.Fatalf("announced %v, want imports and library", got)
		}
	}
	if !got["imports"] || !got["library"] {
		t.Fatalf("announced %v", got)
	}

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/sources/1/delete", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/devices", nil))
	select {
	case topic := <-topics:
		t.Fatalf("a refused action or a read announced %q", topic)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestTopicsTravelAsNamedEvents(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := writeTopics(rec, map[string]bool{"library": true, "imports": true}); err != nil {
		t.Fatal(err)
	}
	want := "event: imports\ndata: imports\n\nevent: library\ndata: library\n\n"
	if got := rec.Body.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

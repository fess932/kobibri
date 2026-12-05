package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fess932/kobibri/internal/events"
)

func TestAnActionAnnouncesWhatItChangedOnlyWhenItSucceeds(t *testing.T) {
	s := &Server{events: events.New()}
	topics, stop := s.events.Subscribe()
	defer stop()
	status := http.StatusSeeOther
	h := s.emits(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }, events.Sources, events.Library)

	h(httptest.NewRecorder(), httptest.NewRequest("POST", "/sources/1/edit", nil))
	for _, want := range []events.Topic{events.Sources, events.Library} {
		select {
		case got := <-topics:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("%q was never announced", want)
		}
	}

	status = http.StatusForbidden
	h(httptest.NewRecorder(), httptest.NewRequest("POST", "/sources/1/edit", nil))
	select {
	case got := <-topics:
		t.Fatalf("a refused action announced %q", got)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestTopicsTravelAsNamedEvents(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := writeTopics(rec, map[events.Topic]bool{events.Library: true, events.Imports: true}); err != nil {
		t.Fatal(err)
	}
	want := "event: imports\ndata: imports\n\nevent: library\ndata: library\n\n"
	if got := rec.Body.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestEveryPostAnnouncesItsSection(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	quiet := map[string]bool{"POST /language": true, "POST /login": true, "POST /logout": true, "POST /imports/lookup": true}
	for _, line := range strings.Split(string(src), "\n") {
		i := strings.Index(line, `mux.HandleFunc("POST `)
		if i < 0 {
			continue
		}
		route := line[i+len(`mux.HandleFunc("`):]
		route = route[:strings.Index(route, `"`)]
		if !quiet[route] && !strings.Contains(line, "s.emits(") {
			t.Errorf("%s changes something but announces nothing", route)
		}
	}
}

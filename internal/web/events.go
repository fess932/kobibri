package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	eventsSettle    = 300 * time.Millisecond
	eventsKeepAlive = 30 * time.Second
)

type hub struct {
	mu   sync.Mutex
	subs map[chan string]struct{}
}

func newHub() *hub { return &hub{subs: map[chan string]struct{}{}} }

func (h *hub) publish(topics ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		for _, t := range topics {
			select {
			case ch <- t:
			default:
			}
		}
	}
}

func (h *hub) subscribe() (<-chan string, func()) {
	ch := make(chan string, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (s *Server) Publish(topics ...string) { s.events.publish(topics...) }

func (s *Server) PublishAfter(next http.Handler, topics ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		s.events.publish(topics...)
	})
}

func (s *Server) relayBackgroundChanges(ctx context.Context) {
	if s.scheduler != nil {
		s.scheduler.OnScanFinished(func() { s.events.publish("library", "sources") })
	}
	if s.imports == nil {
		return
	}
	go func() {
		for {
			changed := s.imports.Changed()
			select {
			case <-ctx.Done():
				return
			case <-changed:
				s.events.publish("imports")
			}
		}
	}()
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return
	}

	topics, unsubscribe := s.events.subscribe()
	defer unsubscribe()
	keepAlive := time.NewTimer(eventsKeepAlive)
	defer keepAlive.Stop()
	for {
		pending := map[string]bool{}
		select {
		case <-r.Context().Done():
			return
		case <-s.background.Done():
			return
		case <-keepAlive.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil || rc.Flush() != nil {
				return
			}
			keepAlive.Reset(eventsKeepAlive)
			continue
		case t := <-topics:
			pending[t] = true
		}
		settle := time.NewTimer(eventsSettle)
	collect:
		for {
			select {
			case <-r.Context().Done():
				settle.Stop()
				return
			case t := <-topics:
				pending[t] = true
			case <-settle.C:
				break collect
			}
		}
		if err := writeTopics(w, pending); err != nil || rc.Flush() != nil {
			return
		}
		keepAlive.Reset(eventsKeepAlive)
	}
}

func writeTopics(w http.ResponseWriter, pending map[string]bool) error {
	names := make([]string, 0, len(pending))
	for t := range pending {
		names = append(names, t)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, t := range names {
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", t, t)
	}
	_, err := w.Write([]byte(b.String()))
	return err
}

var mutationTopics = map[string][]string{
	"imports": {"imports", "library"},
	"sources": {"sources", "library"},
	"books":   {"library"},
	"series":  {"library"},
	"uploads": {"uploads", "library"},
	"devices": {"devices"},
	"users":   {"users"},
}

func (s *Server) publishMutations(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/opds") {
			next.ServeHTTP(w, r)
			s.events.publish("devices")
			return
		}
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if rec.status >= 400 {
			return
		}
		section, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if topics := mutationTopics[section]; len(topics) > 0 {
			s.events.publish(topics...)
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(status int) {
	if !w.wrote {
		w.status, w.wrote = status, true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var liveTopics = map[string]string{
	"dashboard": "library sources devices",
	"library":   "library",
	"series":    "library",
	"stats":     "library devices",
	"devices":   "devices",
	"sources":   "sources library",
	"users":     "users",
	"uploads":   "uploads library",
}

func liveTrigger(topics string) string {
	var parts []string
	for _, t := range strings.Fields(topics) {
		parts = append(parts, t+" from:body")
	}
	return strings.Join(parts, ", ")
}

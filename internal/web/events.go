package web

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/fess932/kobibri/internal/events"
)

const (
	eventsSettle    = 300 * time.Millisecond
	eventsKeepAlive = 30 * time.Second
)

var pageTopics = map[string][]events.Topic{
	"dashboard.gohtml":  {events.Library, events.Sources, events.Devices},
	"library.gohtml":    {events.Library},
	"series.gohtml":     {events.Library},
	"series_one.gohtml": {events.Library},
	"book.gohtml":       {events.Library, events.Devices},
	"duplicates.gohtml": {events.Library},
	"stats.gohtml":      {events.Library, events.Devices},
	"devices.gohtml":    {events.Devices},
	"sources.gohtml":    {events.Sources, events.Library},
	"users.gohtml":      {events.Users},
	"uploads.gohtml":    {events.Uploads, events.Library},
}

func listensTo(topics []events.Topic) string {
	parts := make([]string, len(topics))
	for i, t := range topics {
		parts[i] = string(t) + " from:body"
	}
	return strings.Join(parts, ", ")
}

func (s *Server) emits(next http.HandlerFunc, topics ...events.Topic) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next(rec, r)
		if rec.status < http.StatusBadRequest {
			s.events.Publish(topics...)
		}
	}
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

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if rc.Flush() != nil {
		return
	}

	topics, unsubscribe := s.events.Subscribe()
	defer unsubscribe()
	keepAlive := time.NewTimer(eventsKeepAlive)
	defer keepAlive.Stop()
	for {
		pending := map[events.Topic]bool{}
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
		if writeTopics(w, pending) != nil || rc.Flush() != nil {
			return
		}
		keepAlive.Reset(eventsKeepAlive)
	}
}

func writeTopics(w http.ResponseWriter, pending map[events.Topic]bool) error {
	names := make([]string, 0, len(pending))
	for t := range pending {
		names = append(names, string(t))
	}
	sort.Strings(names)
	var b strings.Builder
	for _, t := range names {
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", t, t)
	}
	_, err := w.Write([]byte(b.String()))
	return err
}

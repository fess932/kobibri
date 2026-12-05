package web

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const (
	importsStreamTick      = 5 * time.Second
	importsStreamSettle    = 500 * time.Millisecond
	importsStreamKeepAlive = 30 * time.Second
)

func (s *Server) handleImportsStream(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	tick := time.NewTicker(importsStreamTick)
	defer tick.Stop()
	var last []byte
	lastWrite := time.Now()
	for {
		changed := s.imports.Changed()
		block, err := s.renderImportsLive(r)
		if err != nil {
			slog.Error("rendering the live imports block", "err", err)
			return
		}
		switch {
		case !bytes.Equal(block, last):
			if err := writeEvent(w, block); err != nil {
				return
			}
			last, lastWrite = block, time.Now()
		case time.Since(lastWrite) >= importsStreamKeepAlive:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			lastWrite = time.Now()
		}
		if err := rc.Flush(); err != nil {
			return
		}

		select {
		case <-r.Context().Done():
			return
		case <-s.background.Done():
			return
		case <-tick.C:
		case <-changed:
			select {
			case <-r.Context().Done():
				return
			case <-time.After(importsStreamSettle):
			}
		}
	}
}

func (s *Server) renderImportsLive(r *http.Request) ([]byte, error) {
	data := importsData{Enabled: true}
	s.fillLiveImports(r.Context(), &data)
	var b bytes.Buffer
	err := s.templates.ExecuteTemplate(&b, "imports-live", s.pageFor(r, page{Data: data}))
	return b.Bytes(), err
}

func writeEvent(w http.ResponseWriter, html []byte) error {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(string(html), "\n"), "\n") {
		b.WriteString("data: ")
		b.WriteString(strings.TrimRight(line, "\r"))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	_, err := w.Write([]byte(b.String()))
	return err
}

package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fess932/kobibri/internal/ranobelib"
	"github.com/fess932/kobibri/internal/store"
)

const (
	ranobeTokenKey   = "ranobelib.token"
	ranobeBookPrefix = "ranobelib.book."
)

var (
	ranobeBase  = ranobelib.DefaultBase
	ranobeDelay = 3 * time.Second
	ranobeRetry = time.Minute
)

type ranobeUpload struct {
	Running      bool
	Total        int
	Done         int
	Skipped      int
	Current      string
	Err          string
	TokenRefused bool
}

type ranobeUploads struct {
	mu     sync.Mutex
	byBook map[string]*ranobeUpload
}

func (u *ranobeUploads) get(bookID string) (ranobeUpload, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	st, ok := u.byBook[bookID]
	if !ok {
		return ranobeUpload{}, false
	}
	return *st, true
}

func (u *ranobeUploads) start(bookID string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if st, ok := u.byBook[bookID]; ok && st.Running {
		return false
	}
	if u.byBook == nil {
		u.byBook = map[string]*ranobeUpload{}
	}
	u.byBook[bookID] = &ranobeUpload{Running: true}
	return true
}

func (u *ranobeUploads) update(bookID string, f func(*ranobeUpload)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if st, ok := u.byBook[bookID]; ok {
		f(st)
	}
}

type ranobeData struct {
	HasToken bool
	Slug     string
	Upload   ranobeUpload
	Started  bool
}

func (s *Server) ranobeData(ctx context.Context, bookID string) ranobeData {
	token, _ := store.GetKV(ctx, s.store.Reader(), ranobeTokenKey)
	slug, _ := store.GetKV(ctx, s.store.Reader(), ranobeBookPrefix+bookID)
	d := ranobeData{HasToken: token != "", Slug: slug}
	d.Upload, d.Started = s.ranobe.get(bookID)
	return d
}

func (s *Server) handleRanobeToken(w http.ResponseWriter, r *http.Request) {
	back := "/imports/" + r.PathValue("id") + "/publish"
	token := strings.TrimSpace(r.FormValue("token"))
	token = strings.TrimPrefix(token, "Bearer ")
	if token == "" {
		redirect(w, r, back, "", "flash.ranobeTokenEmpty")
		return
	}
	if err := store.SetKV(r.Context(), s.store.Writer(), ranobeTokenKey, token); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, back, "flash.ranobeTokenSaved", "")
}

func (s *Server) handleRanobeLink(w http.ResponseWriter, r *http.Request) {
	bookID := r.PathValue("id")
	back := "/imports/" + bookID + "/publish"
	slug, ok := ranobelib.SlugOf(r.FormValue("link"))
	if !ok {
		redirect(w, r, back, "", "flash.ranobeBadLink")
		return
	}
	if err := store.SetKV(r.Context(), s.store.Writer(), ranobeBookPrefix+bookID, slug); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, back, "flash.ranobeLinked", "")
}

func (s *Server) handleRanobeUpload(w http.ResponseWriter, r *http.Request) {
	bookID := r.PathValue("id")
	back := "/imports/" + bookID + "/publish"
	if s.imports == nil {
		redirect(w, r, "/imports", "", "flash.importsOff")
		return
	}
	d := s.ranobeData(r.Context(), bookID)
	if !d.HasToken || d.Slug == "" {
		redirect(w, r, back, "", "flash.ranobeNotReady")
		return
	}
	from, _ := strconv.Atoi(r.FormValue("from"))
	to, _ := strconv.Atoi(r.FormValue("to"))
	if !s.ranobe.start(bookID) {
		redirect(w, r, back, "", "flash.ranobeRunning")
		return
	}
	token, _ := store.GetKV(r.Context(), s.store.Reader(), ranobeTokenKey)
	go s.uploadToRanobe(bookID, d.Slug, token, from, to)
	redirect(w, r, back, "flash.ranobeStarted", "")
}

func (s *Server) uploadToRanobe(bookID, slug, token string, from, to int) {
	ctx := s.background
	err := s.uploadChapters(ctx, bookID, slug, token, from, to)
	s.ranobe.update(bookID, func(st *ranobeUpload) {
		st.Running, st.Current = false, ""
		if err != nil {
			st.Err = err.Error()
			st.TokenRefused = errors.Is(err, ranobelib.ErrToken)
		}
	})
	if err != nil {
		slog.Warn("uploading to ranobelib", "book", bookID, "err", err)
	}
}

func (s *Server) uploadChapters(ctx context.Context, bookID, slug, token string, from, to int) error {
	c := &ranobelib.Client{Base: ranobeBase, Token: token}
	book, err := c.Book(ctx, slug)
	if err != nil {
		return err
	}
	remote, err := c.Chapters(ctx, slug)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, ch := range remote {
		have[ch.Volume+"/"+ch.Number] = true
	}
	texts, err := s.imports.ChapterTexts(ctx, bookID, from, to)
	if err != nil {
		return err
	}
	s.ranobe.update(bookID, func(st *ranobeUpload) { st.Total = len(texts) })
	for _, t := range texts {
		ch := ranobelib.Chapter{Volume: t.Volume, Number: t.Number, Name: t.Name, Paragraphs: t.Paragraphs}
		if ch.Volume == "" {
			ch.Volume = "1"
		}
		if ch.Number == "" {
			ch.Number = strconv.Itoa(t.Index)
		}
		if have[ch.Volume+"/"+ch.Number] {
			s.ranobe.update(bookID, func(st *ranobeUpload) { st.Skipped++ })
			continue
		}
		s.ranobe.update(bookID, func(st *ranobeUpload) { st.Current = t.Title })
		for attempt := 1; ; attempt++ {
			err = c.Create(ctx, book.ID, ch)
			if !errors.Is(err, ranobelib.ErrThrottle) || attempt == 3 {
				break
			}
			if err := sleep(ctx, ranobeRetry); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
		s.ranobe.update(bookID, func(st *ranobeUpload) { st.Done++ })
		if err := sleep(ctx, ranobeDelay); err != nil {
			return err
		}
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

package web

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fess932/kobibri/internal/audiobook"
	"github.com/fess932/kobibri/internal/webimport"
)

const maxVoiceUpload = 20 << 20

func voiceBack(r *http.Request) string {
	return "/imports/" + r.PathValue("id") + "/publish#voice"
}

func (s *Server) voiceDone(w http.ResponseWriter, r *http.Request, back, ok string, err error) {
	switch {
	case err == nil:
		redirect(w, r, back, ok, "")
	case errors.Is(err, webimport.ErrVoiceOff):
		redirect(w, r, back, "", "flash.voiceOff")
	case errors.Is(err, audiobook.ErrTooLong):
		redirect(w, r, back, "", "flash.voiceTooLong")
	case errors.Is(err, webimport.ErrNoBookVoice):
		redirect(w, r, back, "", "flash.voiceNone")
	case errors.Is(err, webimport.ErrNotTranslated):
		redirect(w, r, back, "", "flash.voiceNotTranslated")
	case errors.Is(err, audiobook.ErrVoiceUsed):
		redirect(w, r, back, "", "flash.voiceUsed")
	case errors.Is(err, audiobook.ErrNoVoice), errors.Is(err, webimport.ErrNotImported):
		http.NotFound(w, r)
	default:
		redirect(w, r, back, "", Msg("flash.voiceFailed", err.Error()))
	}
}

func (s *Server) handleVoiceMake(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	s.voiceDone(w, r, voiceBack(r), "flash.voiceMaking", s.imports.MakeVoices(r.Context(), r.PathValue("id")))
}

func (s *Server) handleVoiceKeep(w http.ResponseWriter, r *http.Request) {
	seed, err := strconv.Atoi(r.FormValue("seed"))
	if s.imports == nil || err != nil {
		http.NotFound(w, r)
		return
	}
	s.voiceDone(w, r, voiceBack(r), "flash.voiceChosen", s.imports.KeepCandidate(r.Context(), r.PathValue("id"), seed))
}

func (s *Server) handleVoiceUse(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	s.voiceDone(w, r, voiceBack(r), "flash.voiceChosen", s.imports.UseVoice(r.PathValue("id"), r.FormValue("voice")))
}

func (s *Server) handleVoiceUpload(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	back := voiceBack(r)
	r.Body = http.MaxBytesReader(w, r.Body, maxVoiceUpload+(1<<20))
	f, _, err := r.FormFile("audio")
	if err != nil {
		redirect(w, r, back, "", "flash.voiceNoFile")
		return
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(f)
	if err != nil {
		s.voiceDone(w, r, back, "", err)
		return
	}
	text := strings.TrimSpace(r.FormValue("text"))
	if text == "" {
		redirect(w, r, back, "", "flash.voiceNoText")
		return
	}
	wav, err := audiobook.ToWAV(r.Context(), raw)
	if err != nil {
		s.voiceDone(w, r, back, "", err)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = T(langOf(r), "voice.uploaded")
	}
	id, err := s.imports.Voices().Add(name, wav, text)
	if err != nil {
		s.voiceDone(w, r, back, "", err)
		return
	}
	s.voiceDone(w, r, back, "flash.voiceChosen", s.imports.UseVoice(r.PathValue("id"), id))
}

func (s *Server) handleVoiceChapter(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if s.imports == nil || err != nil {
		http.NotFound(w, r)
		return
	}
	back := "/imports/" + r.PathValue("id") + "/publish#ch-" + strconv.Itoa(index)
	s.voiceDone(w, r, back, "flash.voiceChapterQueued", s.imports.VoiceChapter(r.Context(), r.PathValue("id"), index))
}

func (s *Server) handleVoicing(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	on := r.FormValue("on") == "1"
	ok := "flash.voicingOff"
	if on {
		ok = "flash.voicingOn"
	}
	s.voiceDone(w, r, voiceBack(r), ok, s.imports.SetVoicing(r.Context(), r.PathValue("id"), on))
}

func (s *Server) handleVoiceRename(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	s.voiceDone(w, r, voiceBack(r), "flash.voiceRenamed", s.imports.Voices().Rename(r.PathValue("voice"), r.FormValue("name")))
}

func (s *Server) handleVoiceDelete(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	s.voiceDone(w, r, voiceBack(r), "flash.voiceDeleted", s.imports.Voices().Delete(r.PathValue("voice")))
}

func (s *Server) handleVoiceFile(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	p, err := s.imports.Voices().VoiceWAV(strings.TrimSuffix(r.PathValue("voice"), ".wav"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveAudio(w, r, p)
}

func (s *Server) handleVoiceCandidate(w http.ResponseWriter, r *http.Request) {
	seed, err := strconv.Atoi(strings.TrimSuffix(r.PathValue("seed"), ".wav"))
	if s.imports == nil || err != nil {
		http.NotFound(w, r)
		return
	}
	p, err := s.imports.Voices().CandidateWAV(r.PathValue("id"), seed)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveAudio(w, r, p)
}

func (s *Server) handleChapterAudio(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if s.imports == nil || err != nil {
		http.NotFound(w, r)
		return
	}
	p, ok := s.imports.Voices().ChapterAudio(r.PathValue("id"), index)
	if !ok {
		http.NotFound(w, r)
		return
	}
	serveAudio(w, r, p)
}

func (s *Server) handleChapterTrack(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.PathValue("index"))
	if s.imports == nil || err != nil {
		http.NotFound(w, r)
		return
	}
	data, err := s.imports.Voices().ChapterTrack(r.Context(), r.PathValue("id"), index)
	if errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("building a chapter's track", "book", r.PathValue("id"), "chapter", index, "err", err)
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=60")
	_, _ = w.Write(data)
}

func serveAudio(w http.ResponseWriter, r *http.Request, path string) {
	if filepath.Ext(path) == ".opus" {
		w.Header().Set("Content-Type", "audio/ogg")
	} else {
		w.Header().Set("Content-Type", "audio/wav")
	}
	w.Header().Set("Cache-Control", "private, max-age=60")
	http.ServeFile(w, r, path)
}

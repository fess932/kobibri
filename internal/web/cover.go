package web

import (
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
)

const (
	maxCoverUpload = 20 << 20
	minCoverWidth  = 300
	minCoverHeight = 400
)

func coverBack(r *http.Request) string {
	id := r.PathValue("id")
	if b := r.FormValue("back"); b == "/imports/"+id+"/publish" {
		return b
	}
	return "/books/" + id
}

func (s *Server) handleCoverUpload(w http.ResponseWriter, r *http.Request) {
	back := coverBack(r)
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCoverUpload+(1<<20))
	f, _, err := r.FormFile("cover")
	if err != nil {
		redirect(w, r, back, "", "flash.coverNoFile")
		return
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(f)
	if err != nil {
		redirect(w, r, back, "", "flash.coverTooBig")
		return
	}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		redirect(w, r, back, "", "flash.coverNotImage")
		return
	}
	if b := img.Bounds(); b.Dx() < minCoverWidth || b.Dy() < minCoverHeight {
		redirect(w, r, back, "", "flash.coverTooSmall")
		return
	}
	if format != "jpeg" {
		var out bytes.Buffer
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}); err != nil {
			redirect(w, r, back, "", "flash.coverNotImage")
			return
		}
		raw = out.Bytes()
	}
	s.coverDone(w, r, raw)
}

func (s *Server) handleCoverReset(w http.ResponseWriter, r *http.Request) {
	if s.imports == nil {
		http.NotFound(w, r)
		return
	}
	s.coverDone(w, r, nil)
}

func (s *Server) coverDone(w http.ResponseWriter, r *http.Request, jpeg []byte) {
	id := r.PathValue("id")
	back := coverBack(r)
	if err := s.imports.SetCover(r.Context(), id, jpeg); err != nil {
		redirect(w, r, back, "", "flash.coverFailed")
		return
	}
	if err := s.imports.StartRebuild(s.background, id); err != nil {
		redirect(w, r, back, "flash.coverLater", "")
		return
	}
	redirect(w, r, back, "flash.coverSaved", "")
}

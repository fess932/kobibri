package webimport

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/fess932/novelkit/job"
	"github.com/fess932/novelkit/markup"
	"github.com/fess932/ntranslate/glossary"
	"github.com/fess932/ntranslate/source"
)

var (
	ErrNotImported    = errors.New("webimport: the book did not come from a link")
	ErrNotTranslation = errors.New("webimport: the book is not a translation")
	ErrNoSuchChapter  = errors.New("webimport: the book has no such chapter")
)

type Publication struct {
	BookID        string
	URL           string
	Title         string
	OriginalTitle string
	Authors       []string
	Genres        []string
	Description   string
	Chapters      []PublishedChapter
	Queued        int
	Collisions    []string
	Mismatches    []string
	Edited        bool
}

// SetDetails keeps the owner's own title, description and authors over the
// translated ones; empty values hand a field back to the translation.
func (im *Importer) SetDetails(ctx context.Context, bookID, title, description string, authors []string) error {
	p, _, err := im.openPublishing(ctx, bookID)
	if err != nil {
		return err
	}
	return p.ts.SetBook(p.remoteID, source.Edit{Title: title, Description: description, Authors: authors})
}

type PublishedChapter struct {
	Index  int
	Volume string
	Number string
	Name   string
	Title  string
	Done   bool
	Queued bool
	Made   source.Made
}

type publishing struct {
	ts        *source.Translated
	remoteID  string
	editionID string
	job       *job.Job
}

func (im *Importer) openPublishing(ctx context.Context, bookID string) (*publishing, string, error) {
	var rawURL, editionID, jobDir string
	err := im.store.Reader().QueryRowContext(ctx, `
		select w.url, w.edition_id, w.job_dir from web_imports w
		join source_books sb on sb.id = w.source_book_id
		where sb.book_id = ? limit 1`, bookID).Scan(&rawURL, &editionID, &jobDir)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotImported
	}
	if err != nil {
		return nil, "", err
	}
	src, remoteID, err := im.resolve(rawURL)
	if err != nil {
		return nil, "", err
	}
	ts, ok := src.(*source.Translated)
	if !ok {
		return nil, "", ErrNotTranslation
	}
	j, err := im.jobs.Open(filepath.Join(im.jobs.Root(), jobDir))
	if err != nil {
		return nil, "", err
	}
	return &publishing{ts: ts, remoteID: remoteID, editionID: editionID, job: j}, rawURL, nil
}

func (im *Importer) Publication(ctx context.Context, bookID string) (*Publication, error) {
	p, rawURL, err := im.openPublishing(ctx, bookID)
	if err != nil {
		return nil, err
	}
	st := p.job.State()
	pub := &Publication{
		BookID:        bookID,
		URL:           rawURL,
		Title:         st.Book.Title,
		OriginalTitle: st.Book.OriginalTitle,
		Authors:       st.Book.Authors,
		Genres:        st.Book.Genres,
		Description:   plainText(st.Book.Description),
	}
	if e := p.ts.Edited(p.remoteID); e.Title != "" || e.Description != "" || len(e.Authors) > 0 {
		pub.Edited = true
		if e.Title != "" {
			pub.Title = e.Title
		}
		if e.Description != "" {
			pub.Description = e.Description
		}
		if len(e.Authors) > 0 {
			pub.Authors = e.Authors
		}
	}
	if g, err := glossary.Load(filepath.Join(p.ts.BookDir(p.remoteID), "glossary.json")); err == nil {
		for _, c := range g.Collisions() {
			var sources []string
			for _, e := range c {
				sources = append(sources, e.Source)
			}
			pub.Collisions = append(pub.Collisions, strings.Join(sources, ", ")+" → "+c[0].Target)
		}
		for _, m := range g.Mismatches() {
			pub.Mismatches = append(pub.Mismatches, m[0].Source+" → "+m[0].Target+" · "+m[1].Source+" → "+m[1].Target)
		}
	}
	for _, ch := range st.Chapters {
		queued := p.ts.IsQueued(p.remoteID, p.editionID, ch.Info())
		made, _ := p.ts.MadeBy(p.remoteID, p.editionID, ch.Info())
		if queued {
			pub.Queued++
		}
		pub.Chapters = append(pub.Chapters, PublishedChapter{
			Index: ch.Index, Volume: ch.Volume, Number: ch.Number, Name: ch.Name, Title: ch.Title(), Done: ch.Done, Queued: queued, Made: made,
		})
	}
	return pub, nil
}

func plainText(description string) string {
	if !strings.HasPrefix(strings.TrimSpace(description), "<") {
		return strings.TrimSpace(description)
	}
	var paragraphs []string
	for p := range strings.SplitSeq(markup.HTML(description).PlainText(), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	return strings.Join(paragraphs, "\n\n")
}

func (im *Importer) Retranslate(ctx context.Context, bookID string, index int) error {
	p, _, err := im.openPublishing(ctx, bookID)
	if err != nil {
		return err
	}
	for _, ch := range p.job.State().Chapters {
		if ch.Index == index {
			if err := p.ts.Retranslate(p.remoteID, p.editionID, ch.Info()); err != nil {
				return err
			}
			im.poke()
			return nil
		}
	}
	return ErrNoSuchChapter
}

func (im *Importer) WriteChapters(ctx context.Context, bookID, info string, w io.Writer) error {
	p, _, err := im.openPublishing(ctx, bookID)
	if err != nil {
		return err
	}
	st := p.job.State()
	z := zip.NewWriter(w)
	if err := addFile(z, "info.txt", []byte(info)); err != nil {
		return err
	}
	if st.Cover != nil {
		if cover, err := os.ReadFile(filepath.Join(p.job.Dir(), "assets", st.Cover.File)); err == nil {
			if err := addFile(z, st.Cover.File, cover); err != nil {
				return err
			}
		}
	}
	chapters, err := p.texts(ctx, 0, 0)
	if err != nil {
		return err
	}
	for _, ch := range chapters {
		text := ch.Title + "\n\n" + strings.Join(ch.Paragraphs, "\n\n") + "\n"
		if err := addFile(z, chapterFileName(ch.Index, ch.Title), []byte(text)); err != nil {
			return err
		}
	}
	return z.Close()
}

type ChapterText struct {
	Index      int
	Volume     string
	Number     string
	Name       string
	Title      string
	Paragraphs []string
}

func (im *Importer) ChapterTexts(ctx context.Context, bookID string, from, to int) ([]ChapterText, error) {
	p, _, err := im.openPublishing(ctx, bookID)
	if err != nil {
		return nil, err
	}
	return p.texts(ctx, from, to)
}

func (p *publishing) texts(ctx context.Context, from, to int) ([]ChapterText, error) {
	var out []ChapterText
	for _, ch := range p.job.State().Chapters {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !ch.Done || ch.Index < from || (to > 0 && ch.Index > to) {
			continue
		}
		chapter, err := p.job.LoadChapter(p.ts, ch.Index)
		if err != nil {
			return nil, fmt.Errorf("chapter %d: %w", ch.Index, err)
		}
		var paragraphs []string
		for para := range strings.SplitSeq(chapter.Content.PlainText(), "\n\n") {
			if para = strings.TrimSpace(para); para != "" {
				paragraphs = append(paragraphs, para)
			}
		}
		out = append(out, ChapterText{
			Index: ch.Index, Volume: ch.Volume, Number: ch.Number, Name: ch.Name,
			Title: ch.Title(), Paragraphs: paragraphs,
		})
	}
	return out, nil
}

func addFile(z *zip.Writer, name string, data []byte) error {
	f, err := z.Create(name)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return err
}

func chapterFileName(index int, title string) string {
	clean := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' {
			return -1
		}
		return r
	}, title)
	if r := []rune(strings.TrimSpace(clean)); len(r) > 80 {
		clean = string(r[:80])
	}
	return fmt.Sprintf("%04d %s.txt", index, strings.TrimSpace(clean))
}

func (im *Importer) IsTranslation(ctx context.Context, bookID string) bool {
	if len(im.translated) == 0 {
		return false
	}
	var provider string
	err := im.store.Reader().QueryRowContext(ctx, `
		select w.provider from web_imports w
		join source_books sb on sb.id = w.source_book_id
		where sb.book_id = ? limit 1`, bookID).Scan(&provider)
	return err == nil && im.translated[provider] != nil
}

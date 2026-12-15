package webimport

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRetranslatedChapterReachesTheBook(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{chapters: 3}
	var prefix atomic.Value
	prefix.Store("Перевод: ")
	model := fakeModelServerSaying(t, func() string { return prefix.Load().(string) })
	im := newTranslatingImporter(t, src, model.URL)

	first, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for progressed, _ := im.translateRound(ctx); progressed; progressed, _ = im.translateRound(ctx) {
	}
	pub, err := im.Publication(ctx, first.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pub.Chapters) != 3 || !pub.Chapters[2].Done || pub.Queued != 0 {
		t.Fatalf("publication before: %+v", pub)
	}

	if err := im.Retranslate(ctx, first.BookID, 99); err == nil {
		t.Error("queueing a chapter the book does not have")
	}
	prefix.Store("Новый перевод: ")
	if err := im.Retranslate(ctx, first.BookID, 1); err != nil {
		t.Fatal(err)
	}
	if pub, _ := im.Publication(ctx, first.BookID); pub.Queued != 1 || !pub.Chapters[0].Queued {
		t.Fatalf("chapter 1 is not shown as queued: %+v", pub.Chapters)
	}
	chapterTwo := filepath.Join(translatedOf(im).BookDir("soak-1"), "main", "c2.json")
	untouched, _ := os.ReadFile(chapterTwo)

	for progressed, _ := im.translateRound(ctx); progressed; progressed, _ = im.translateRound(ctx) {
	}

	after, _ := im.Publication(ctx, first.BookID)
	if after.Queued != 0 {
		t.Fatalf("still queued after the round: %+v", after.Chapters)
	}
	if !strings.Contains(after.Chapters[0].Title, "Новый перевод") || strings.Contains(after.Chapters[1].Title, "Новый перевод") {
		t.Errorf("chapter headings after the retranslation: %q, %q", after.Chapters[0].Title, after.Chapters[1].Title)
	}
	if again, _ := os.ReadFile(chapterTwo); string(again) != string(untouched) {
		t.Error("a chapter nobody asked for was translated again")
	}
	var zipped bytes.Buffer
	if err := im.WriteChapters(ctx, first.BookID, "info", &zipped); err != nil {
		t.Fatal(err)
	}
	files := unzip(t, zipped.Bytes())
	var one, two string
	for name, text := range files {
		switch {
		case strings.HasPrefix(name, "0001 "):
			one = text
		case strings.HasPrefix(name, "0002 "):
			two = text
		}
	}
	if !strings.Contains(one, "Новый перевод:") {
		t.Errorf("the book still holds the old translation of chapter 1:\n%s", one)
	}
	if strings.Contains(two, "Новый перевод:") || !strings.Contains(two, "Перевод:") {
		t.Errorf("chapter 2 changed:\n%s", two)
	}
	cover := false
	for name := range files {
		cover = cover || strings.HasPrefix(name, "cover.")
	}
	if files["info.txt"] != "info" || !cover || len(files) != 5 {
		t.Errorf("zip holds %d files, cover %v", len(files), cover)
	}
	events, err := im.Events(ctx, 1)
	if err != nil || len(events) != 1 || events[0].Kind != EventRetranslated {
		t.Fatalf("last event %+v, %v; want a retranslation", events, err)
	}
}

func unzip(t *testing.T, raw []byte) map[string]string {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		out[f.Name] = string(b)
	}
	return out
}

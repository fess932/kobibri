package webimport

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestTheOwnersCoverOutlivesTheSitesOne(t *testing.T) {
	ctx := context.Background()
	im, _ := newImporter(t, &fakeSource{chapters: 2})
	if _, err := im.Import(ctx, fakeURL, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	jobs, _ := filepath.Glob(filepath.Join(filepath.Dir(im.booksDir), "jobs", "*"))
	if len(jobs) != 1 {
		t.Fatalf("jobs: %v", jobs)
	}
	own := filepath.Join(filepath.Dir(im.booksDir), "covers", filepath.Base(jobs[0])+".jpg")
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	want := largePNG()
	if err := os.WriteFile(own, want, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := im.Import(ctx, fakeURL, ImportOptions{Rebuild: true}); err != nil {
		t.Fatal(err)
	}
	covers, _ := filepath.Glob(filepath.Join(jobs[0], "assets", "cover.*[^e]"))
	if len(covers) != 1 {
		t.Fatalf("covers: %v", covers)
	}
	site, err := os.ReadFile(covers[0] + ".site")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(covers[0]); !bytes.Equal(got, want) {
		t.Error("the site's cover came back over the owner's")
	}
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	if _, err := im.Import(ctx, fakeURL, ImportOptions{Rebuild: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(covers[0]); !bytes.Equal(got, site) {
		t.Error("the site's cover did not come back")
	}
	if _, err := os.Stat(covers[0] + ".site"); err == nil {
		t.Error("the set-aside copy stayed")
	}
}

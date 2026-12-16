package webimport

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/fess932/novelkit/job"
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
	st := jobState(t, jobs[0])
	if st.Cover == nil {
		t.Fatal("no cover")
	}
	cover := filepath.Join(jobs[0], "assets", st.Cover.File)
	if got, _ := os.ReadFile(cover); !bytes.Equal(got, want) {
		t.Error("the site's cover came back over the owner's")
	}
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	if _, err := im.Import(ctx, fakeURL, ImportOptions{Rebuild: true}); err != nil {
		t.Fatal(err)
	}
	st = jobState(t, jobs[0])
	if got, _ := os.ReadFile(filepath.Join(jobs[0], "assets", st.Cover.File)); bytes.Equal(got, want) {
		t.Error("the site's cover did not come back")
	}
}

func jobState(t *testing.T, dir string) job.State {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "job.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st job.State
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

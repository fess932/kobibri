package webimport

import (
	"context"
	"testing"
	"time"
)

func TestAnImportCutShortByARestartResumes(t *testing.T) {
	ctx := context.Background()
	im, _ := newImporter(t, &fakeSource{chapters: 3})

	im.markStarted(ctx, fakeURL, ImportOptions{}, true)
	im.ResumeStarted(ctx)
	for deadline := time.Now().Add(5 * time.Second); im.Busy(); {
		if time.Now().After(deadline) {
			t.Fatal("the resumed import did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}

	list, err := im.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("the resumed import is not in the library: %+v %v", list, err)
	}
	if left := im.importList(ctx, startedKey); len(left) != 0 {
		t.Fatalf("a finished import is still remembered as started: %+v", left)
	}
}

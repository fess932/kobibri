package webimport

import (
	"context"
	"testing"
)

func TestAPausedBookIsLeftAloneUntilResumed(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{chapters: 3}
	im, _ := newImporter(t, src)

	first, err := im.Import(ctx, fakeURL, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := im.Pause(ctx, first.BookID); err != nil {
		t.Fatal(err)
	}

	src.chapters = 5
	fetched := src.fetched
	im.RefreshAll(ctx)
	if src.fetched != fetched {
		t.Fatalf("a paused book was checked: %d chapters fetched", src.fetched-fetched)
	}
	if _, err := im.Import(ctx, fakeURL, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if src.fetched != fetched {
		t.Fatalf("a paused book downloaded %d new chapters", src.fetched-fetched)
	}
	list, err := im.List(ctx)
	if err != nil || len(list) != 1 || !list[0].Paused {
		t.Fatalf("the list does not show the book paused: %+v %v", list, err)
	}

	if err := im.setPaused(ctx, first.BookID, false); err != nil {
		t.Fatal(err)
	}
	im.RefreshAll(ctx)
	if src.fetched-fetched != 2 {
		t.Fatalf("after resuming %d chapters were fetched, want the 2 new ones", src.fetched-fetched)
	}
}

func TestAPausedBookLeavesTheTranslationQueue(t *testing.T) {
	ctx := context.Background()
	im := newTranslatingImporter(t, &fakeSource{chapters: 3}, fakeModelServer(t).URL)
	first, err := im.Import(ctx, fakeURL, ImportOptions{EditionID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := im.Pause(ctx, first.BookID); err != nil {
		t.Fatal(err)
	}
	if queue, _ := im.TranslationQueue(ctx); len(queue) != 0 {
		t.Fatalf("a paused book is still in the queue: %+v", queue)
	}
}

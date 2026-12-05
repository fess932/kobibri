package webimport

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fess932/novelkit/novel"
	"github.com/fess932/novelkit/sources/freewebnovel"
)

type stuckSource struct {
	fakeSource
	im        *Importer
	challenge bool
}

func (s *stuckSource) Book(ctx context.Context, _ string) (*novel.Book, error) {
	if s.challenge {
		s.im.browserNotice(freewebnovel.Notice{Kind: "challenge"})
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestLookupGivesUpOnABotCheck(t *testing.T) {
	defer func(w, l time.Duration) { challengeWindow, lookupTimeout = w, l }(challengeWindow, lookupTimeout)
	challengeWindow, lookupTimeout = 50*time.Millisecond, 5*time.Second

	src := &stuckSource{challenge: true}
	im, _ := newImporter(t, src)
	src.im = im

	start := time.Now()
	_, err := im.Editions(context.Background(), fakeURL)
	if !errors.Is(err, ErrSiteBlocked) {
		t.Fatalf("got %v, want ErrSiteBlocked", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
}

func TestLookupStopsWhenTheSiteNeverAnswers(t *testing.T) {
	defer func(l time.Duration) { lookupTimeout = l }(lookupTimeout)
	lookupTimeout = 50 * time.Millisecond

	src := &stuckSource{}
	im, _ := newImporter(t, src)
	src.im = im

	if _, err := im.Editions(context.Background(), fakeURL); !errors.Is(err, ErrSiteSlow) {
		t.Fatalf("got %v, want ErrSiteSlow", err)
	}
}

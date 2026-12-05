package events

import (
	"testing"
	"time"
)

func TestEverySubscriberHearsEveryTopic(t *testing.T) {
	b := New()
	one, stopOne := b.Subscribe()
	two, stopTwo := b.Subscribe()
	defer stopOne()

	b.Publish(Library, Devices)
	for _, ch := range []<-chan Topic{one, two} {
		for _, want := range []Topic{Library, Devices} {
			select {
			case got := <-ch:
				if got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
			case <-time.After(time.Second):
				t.Fatalf("%q never arrived", want)
			}
		}
	}

	stopTwo()
	b.Publish(Users)
	select {
	case got := <-two:
		t.Fatalf("an unsubscribed listener still heard %q", got)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestASlowListenerNeverBlocksThePublisher(t *testing.T) {
	b := New()
	_, stop := b.Subscribe()
	defer stop()
	done := make(chan struct{})
	go func() {
		for range 1000 {
			b.Publish(Imports)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("publishing waited on a listener that does not read")
	}
}

func TestNoBusIsAQuietBus(t *testing.T) {
	var b *Bus
	b.Publish(Library)
}

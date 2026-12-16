package events

import "sync"

type Topic string

const (
	Library Topic = "library"
	Sources Topic = "sources"
	Devices Topic = "devices"
	Users   Topic = "users"
	Uploads Topic = "uploads"
	Imports Topic = "imports"
)

var All = []Topic{Library, Sources, Devices, Users, Uploads, Imports}

type Bus struct {
	mu   sync.Mutex
	subs map[chan Topic]struct{}
}

func New() *Bus { return &Bus{subs: map[chan Topic]struct{}{}} }

func (b *Bus) Publish(topics ...Topic) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		for _, t := range topics {
			select {
			case ch <- t:
			default:
			}
		}
	}
}

func (b *Bus) Subscribe() (<-chan Topic, func()) {
	ch := make(chan Topic, 64)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

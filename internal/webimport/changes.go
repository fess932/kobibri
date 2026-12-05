package webimport

import "sync"

type changes struct {
	mu sync.Mutex
	ch chan struct{}
}

func (c *changes) notify() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ch != nil {
		close(c.ch)
		c.ch = nil
	}
}

func (c *changes) watch() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ch == nil {
		c.ch = make(chan struct{})
	}
	return c.ch
}

func (im *Importer) Changed() <-chan struct{} { return im.changes.watch() }

package server

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// A page of a comic on a slow network drive takes a while, and whoever reads waits
// for it at every turn. So once a page was slow, the next few are read before they
// are asked for, and kept in memory until they are. A fast drive needs none of it.
// It ends when the comic has its copy on this disk (reading_copy.go).

const (
	pagesAheadOf  = 4        // how many, after the last page asked for
	mostAheadHeld = 64 << 20 // together, of all comics
)

// slowPage is what a page takes from a drive that is worth it; a var for tests.
var slowPage = 40 * time.Millisecond

var aheadHeld atomic.Int64 // bytes of pages nobody asked for yet

// pagesAhead are the pages of one open comic that are on their way, for someone
// or ahead of them, and those that wait to be asked for.
type pagesAhead struct {
	mu      sync.Mutex
	pages   map[int]*aheadPage
	top     int  // the last page asked for
	slow    bool // the last page read took long
	running bool
	closed  bool // the comic is let go
}

type aheadPage struct {
	done        chan struct{} // closed when what follows is there
	data        []byte        // never changed: several may send it
	contentType string
	err         error

	asked bool // under mu: someone wants it, so it isn't kept after that
}

var errNotRead = errors.New("the page was not read")

// page reads a page whole, or takes the one that was read ahead.
func (c *cachedArchive) page(ctx context.Context, i int) ([]byte, string, error) {
	a := &c.ahead
	a.mu.Lock()
	if i > a.top || i < a.top-2*pagesAheadOf { // turned on, or went back to read again
		a.top = i
	}
	p, known := a.pages[i]
	if known {
		p.asked = true
		if p.ready() {
			a.forgetLocked(i)
		}
	} else {
		p = a.startLocked(i)
		p.asked = true
	}
	a.mu.Unlock()
	if !known {
		c.fetch(i, p)
		return p.data, p.contentType, p.err
	}
	select {
	case <-p.done:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	if p.err != nil { // that was for nobody: now it counts
		p = &aheadPage{done: make(chan struct{}), asked: true}
		c.fetch(i, p)
	}
	return p.data, p.contentType, p.err
}

func (p *aheadPage) ready() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (a *pagesAhead) startLocked(i int) *aheadPage {
	p := &aheadPage{done: make(chan struct{}), err: errNotRead}
	if a.pages == nil {
		a.pages = map[int]*aheadPage{}
	}
	a.pages[i] = p
	return p
}

// forgetLocked drops a page that is here. Who waits for it has it already.
func (a *pagesAhead) forgetLocked(i int) {
	aheadHeld.Add(-int64(len(a.pages[i].data)))
	delete(a.pages, i)
}

func (c *cachedArchive) fetch(i int, p *aheadPage) {
	began := time.Now()
	defer func() {
		a := &c.ahead
		a.mu.Lock()
		defer a.mu.Unlock()
		if p.err == nil {
			a.slow = time.Since(began) >= slowPage
		}
		close(p.done)
		if a.pages[i] != p {
			return
		}
		aheadHeld.Add(int64(len(p.data)))
		if p.asked || p.err != nil || a.closed {
			a.forgetLocked(i)
		}
	}()
	rc, contentType, err := c.pageAt(i)
	if err != nil {
		p.err = err
		return
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	p.data, p.contentType, p.err = data, contentType, err
}

// readAhead gets the next pages ready when this comic's drive is slow. It returns
// at once. Call it while the comic is in use.
func (c *cachedArchive) readAhead() {
	a := &c.ahead
	a.mu.Lock()
	begin := a.slow && !a.running && !a.closed
	if begin {
		a.running = true
	}
	a.mu.Unlock()
	if !begin {
		return
	}
	archiveMu.Lock()
	c.users++
	archiveMu.Unlock()
	go func() {
		defer caught("reading pages ahead", nil)
		defer c.release()
		for {
			i, p := c.nextAhead()
			if p == nil {
				return
			}
			// Whoever waits for a page now goes first.
			for end := time.Now().Add(mostWait); pagesUnderway.Load() > 0 && time.Now().Before(end); {
				time.Sleep(5 * time.Millisecond)
			}
			c.fetch(i, p)
		}
	}()
}

// nextAhead says which page to read next, or nil when there is no more to do. It
// forgets those that were passed by.
func (c *cachedArchive) nextAhead() (int, *aheadPage) {
	c.mu.RLock()
	count := c.reader.PageCount()
	c.mu.RUnlock()
	a := &c.ahead
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, p := range a.pages {
		if (i < a.top || i > a.top+pagesAheadOf) && p.ready() {
			a.forgetLocked(i)
		}
	}
	if a.slow && !a.closed && aheadHeld.Load() < mostAheadHeld {
		for i := a.top + 1; i <= a.top+pagesAheadOf && i < count; i++ {
			if a.pages[i] == nil {
				return i, a.startLocked(i)
			}
		}
	}
	a.running = false
	return 0, nil
}

// close lets go of the pages nobody asked for.
func (a *pagesAhead) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	for i, p := range a.pages {
		if p.ready() {
			a.forgetLocked(i)
		}
	}
}

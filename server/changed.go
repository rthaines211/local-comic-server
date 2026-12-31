package server

import (
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// ChangeWatch scans soon after something in the comics folders changed, so that
// a comic that was just copied shows within a minute. It can't see changes
// itself: the Mac app, which macOS tells of them, reports them with
// POST /library/changed.
//
// It waits until nothing has changed for a moment, though not for good: a long
// copy keeps changing. A scan of a slow drive isn't started over and over
// either: the next one waits longer the longer the last one took.
type ChangeWatch struct {
	scan func() bool // scans now; false when another scan is going on
	on   func() bool // whether LCS may scan by itself

	quiet   time.Duration // without a change
	longest time.Duration // from the first change
	retry   time.Duration // after a scan that couldn't start

	unseen atomic.Bool // see Unseen

	mu      sync.Mutex
	first   time.Time // the first change no scan has seen; zero: none
	last    time.Time
	notTill time.Time // the last scan's pause
	timer   *time.Timer
	going   bool
}

func NewChangeWatch(scan, on func() bool) *ChangeWatch {
	c := &ChangeWatch{scan: scan, on: on, quiet: 5 * time.Second, longest: 30 * time.Second, retry: 5 * time.Second}
	c.unseen.Store(true) // nobody told of what changed before the start
	return c
}

// Unseen reports whether something may have changed that no scan has seen.
func (c *ChangeWatch) Unseen() bool { return c.unseen.Load() }

// Scanning is told that a scan of everything starts, and calls what it returns
// with whether that went well.
func (c *ChangeWatch) Scanning() (ended func(well bool)) {
	c.unseen.Store(false)
	return func(well bool) {
		if !well {
			c.unseen.Store(true)
		}
	}
}

// scanShare: a scan that took t is followed by a pause of scanShare*t.
const scanShare = 4

// Changed is told that something in a comics folder changed.
func (c *ChangeWatch) Changed() {
	c.unseen.Store(true)
	if !c.on() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = time.Now()
	if c.first.IsZero() {
		c.first = c.last
	}
	c.plan()
}

// plan sets the clock for the next scan. The caller holds the lock.
func (c *ChangeWatch) plan() {
	if c.first.IsZero() || c.going {
		return
	}
	at := c.last.Add(c.quiet)
	if limit := c.first.Add(c.longest); at.After(limit) {
		at = limit
	}
	if at.Before(c.notTill) {
		at = c.notTill
	}
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(time.Until(at), c.run)
}

func (c *ChangeWatch) run() {
	c.mu.Lock()
	if c.going || c.first.IsZero() {
		c.mu.Unlock()
		return
	}
	first := c.first
	c.going, c.first = true, time.Time{} // what changes from here on is for the next scan
	c.mu.Unlock()

	began := time.Now()
	scanned := !c.on() || c.scan()

	c.mu.Lock()
	defer c.mu.Unlock()
	c.going = false
	if scanned {
		c.notTill = time.Now().Add(scanShare * time.Since(began))
	} else {
		// The scan that is going on may have been past the folder already.
		if c.notTill = time.Now().Add(c.retry); c.first.IsZero() {
			c.last = first
		}
		c.first = first
	}
	c.plan()
}

// HandleLibraryChanged takes the Mac app's word that something in a comics
// folder changed: POST /library/changed. 202, also when LCS only scans by hand.
func (s *Server) HandleLibraryChanged(w http.ResponseWriter, r *http.Request) {
	if s.Changes != nil {
		s.Changes.Changed()
	}
	w.WriteHeader(http.StatusAccepted)
}

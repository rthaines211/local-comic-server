package server

import (
	"sync"
	"sync/atomic"
	"time"
)

// A scan and someone reading want the same drive, and one on the network or an
// old disk gives each what the other leaves. So while someone reads, a scan reads
// one comic at a time, starts none while a page is on its way, and leaves the
// drive alone for as long as it just used it. It never stops for good: somebody
// can read for hours, and the scan must end.

var (
	pagesUnderway atomic.Int64 // pages being read from a drive now
	lastPageRead  atomic.Int64 // when one last was, in ns
)

// readsPage marks that a page is being read for someone, until the function it
// returns is called. Sending it to a slow device no longer counts.
func readsPage() (done func()) {
	pagesUnderway.Add(1)
	lastPageRead.Store(time.Now().UnixNano())
	return sync.OnceFunc(func() {
		lastPageRead.Store(time.Now().UnixNano())
		pagesUnderway.Add(-1)
	})
}

// readerStays is how long after a page someone still counts as reading; a var for
// tests. A page is looked at for a while.
var readerStays = 30 * time.Second

func someoneReads() bool {
	if pagesUnderway.Load() > 0 {
		return true
	}
	last := lastPageRead.Load()
	return last != 0 && time.Since(time.Unix(0, last)) < readerStays
}

const (
	leastWait = 250 * time.Millisecond
	mostWait  = 2 * time.Second
)

// giveWay is called by a scan before it reads something from a comics drive.
// took is how long it was busy with the drive before that. Without anyone
// reading it returns at once.
func giveWay(took time.Duration) {
	if !someoneReads() {
		return
	}
	time.Sleep(min(took, mostWait))
	// A page that takes long (a drive that is away) must not hold up the scan.
	for end := time.Now().Add(min(max(3*took, leastWait), mostWait)); pagesUnderway.Load() > 0 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
}

// pace is giveWay for a loop that reads one thing after another.
type pace struct{ since time.Time }

func (p *pace) next() {
	if !p.since.IsZero() {
		giveWay(time.Since(p.since))
	}
	p.since = time.Now()
}

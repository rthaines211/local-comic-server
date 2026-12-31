package comicvine

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Kind is a kind of question. ComicVine counts each on its own: "200 requests
// per resource, per hour" (comicvine.gamespot.com/api, read on 2026-12-31).
type Kind string

const (
	Searches Kind = "search"    // for volumes by name
	Volumes  Kind = "volume"    // one volume's details
	Lists    Kind = "issues"    // a volume's issues
	Lookups  Kind = "issue"     // one issue by its number
	Arcs     Kind = "story_arc" // one story arc
)

const (
	// hourly is a little under what ComicVine allows, for requests it counts
	// that didn't seem to get there.
	hourly = 180
	hour   = time.Hour
	// pace is the least time between two requests of any kind. ComicVine blocks
	// for a while who sends "too many requests per second", without a number.
	pace = time.Second
)

// limits counts what was asked in the past hour. It is kept in a file, because
// ComicVine goes on counting while LCS restarts.
type limits struct {
	mu   sync.Mutex
	file string
	now  func() time.Time
	pace time.Duration
	next time.Time        // when the next request may go
	sent map[Kind][]int64 // unix ms, oldest first
}

func newLimits(file string) *limits {
	l := &limits{file: file, now: time.Now, pace: pace, sent: map[Kind][]int64{}}
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &l.sent); err != nil || l.sent == nil {
			l.sent = map[Kind][]int64{}
		}
	}
	return l
}

// left is how many requests of a kind can go now. A time that is still to come
// was written before the clock was set back, and doesn't count.
func (l *limits) left(k Kind) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.leftLocked(k)
}

func (l *limits) leftLocked(k Kind) int {
	now := l.now()
	from, to := now.Add(-hour).UnixMilli(), now.UnixMilli()
	kept := l.sent[k][:0]
	for _, at := range l.sent[k] {
		if at > from && at <= to {
			kept = append(kept, at)
		}
	}
	l.sent[k] = kept
	return max(hourly-len(kept), 0)
}

// free is when at least n requests of a kind can go, as far as LCS counts.
func (l *limits) free(k Kind, n int) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if short := n - l.leftLocked(k); short > 0 && short <= len(l.sent[k]) {
		return time.UnixMilli(l.sent[k][short-1]).Add(hour)
	}
	return l.now()
}

// take counts a request and waits for its turn. It is false when the hour's
// requests of that kind are used up.
func (l *limits) take(k Kind) bool {
	l.mu.Lock()
	if l.leftLocked(k) == 0 {
		l.mu.Unlock()
		return false
	}
	now := l.now()
	l.sent[k] = append(l.sent[k], now.UnixMilli())
	if b, err := json.Marshal(l.sent); err == nil {
		if err := os.MkdirAll(filepath.Dir(l.file), 0o755); err == nil {
			err = os.WriteFile(l.file, b, 0o644)
		}
		if err != nil {
			log.Printf("comicvine: noting a request: %v", err)
		}
	}
	turn := l.next
	if turn.Before(now) || turn.Sub(now) > time.Minute { // or the clock was set back
		turn = now
	}
	l.next = turn.Add(l.pace)
	l.mu.Unlock()
	time.Sleep(turn.Sub(now))
	return true
}

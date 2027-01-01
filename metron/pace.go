package metron

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Metron allows an account 20 requests a minute and 5,000 a day, and says in each
// answer how many are left. Its guide for programs like this one:
// https://metron-project.github.io/blog/api-best-practices

const (
	// every is the time between two requests, which stays under 20 a minute.
	every = 3500 * time.Millisecond
	// longest is how long a request waits for its turn. If it would take longer, the
	// day's requests are used up, and it fails with ErrLimit.
	longest = 90 * time.Second
	// afterLimit is the pause when Metron doesn't say how long.
	afterLimit = time.Minute
)

type pace struct {
	mu    sync.Mutex
	every time.Duration
	next  time.Time // when the next request may go
	until time.Time // Metron asked for a pause until then
	sleep func(time.Duration)
	now   func() time.Time
}

// turn waits until a request may go.
func (p *pace) turn() error {
	p.mu.Lock()
	now := p.now()
	at := p.next
	if p.until.After(at) {
		at = p.until
	}
	if at.Before(now) {
		at = now
	}
	if at.Sub(now) > longest {
		p.mu.Unlock()
		return fmt.Errorf("%w until %s", ErrLimit, at.Format(time.DateTime))
	}
	p.next = at.Add(p.every)
	p.mu.Unlock()
	if d := at.Sub(now); d > 0 {
		p.sleep(d)
	}
	return nil
}

// heard takes from an answer how long to wait before the next request.
func (p *pace) heard(resp *http.Response) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	pause := func(until time.Time) {
		if until.After(p.until) {
			p.until = until
		}
	}
	for _, kind := range []string{"Burst", "Sustained"} {
		left, err := strconv.Atoi(resp.Header.Get("X-RateLimit-" + kind + "-Remaining"))
		if err != nil || left > 0 {
			continue
		}
		if at, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-"+kind+"-Reset"), 10, 64); err == nil {
			pause(time.Unix(at, 0).Add(time.Second))
		}
	}
	if resp.StatusCode != http.StatusTooManyRequests {
		return
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
		pause(now.Add(time.Duration(s+1) * time.Second))
	} else if !p.until.After(now) {
		pause(now.Add(afterLimit))
	}
}

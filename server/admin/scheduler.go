package admin

import (
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/config"
)

// Scheduler scans at intervals, counted from the last scan that went well and
// not from when LCS started: someone who opens LCS for an hour a day still gets
// the daily scan.
type Scheduler struct {
	scanFn func()

	// LastScan tells when the library was last scanned from start to end,
	// whoever asked for it; zero when it never was. Set before Start.
	LastScan func() time.Time
	// Settle is how long after a start an overdue scan waits, so that a device
	// that was waiting for LCS gets its answers first.
	Settle time.Duration
	// Quiet is when no scan may start here; nil for never. A scan runs as soon as
	// they are over. Set before Start.
	Quiet func() config.QuietHours

	// OnBattery, when set, puts a scan off until there is power again. Unchanged,
	// when set, says that nothing changed in the comics folders since the last
	// scan: then one a day is enough, and a drive nobody reads from can sleep.
	// Set both before Start.
	OnBattery func() bool
	Unchanged func() bool

	mu       sync.Mutex
	interval time.Duration
	stop     chan struct{}
	running  bool
	began    time.Time // this schedule
	tried    time.Time // the last scan started here, which may have failed
	held     string    // why one that is due waits, see holdOff
}

// lookEvery is how often the clock is looked at. A single long timer won't do:
// it stands still while a Mac sleeps.
const lookEvery = 15 * time.Second

func NewScheduler(scanFn func()) *Scheduler {
	return &Scheduler{scanFn: scanFn, Settle: 20 * time.Second}
}

func (s *Scheduler) Start(interval string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return
	}
	s.startLocked(interval, s.Settle)
}

func (s *Scheduler) startLocked(interval string, settle time.Duration) {
	s.running = true
	s.stop = make(chan struct{})
	d, err := time.ParseDuration(interval)
	if err != nil || d <= 0 {
		s.interval = 0
		return
	}
	s.interval, s.held = d, ""
	go s.loop(d, settle, s.stop)
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

func (s *Scheduler) stopLocked() {
	if !s.running {
		return
	}
	s.running = false
	close(s.stop)
}

func (s *Scheduler) UpdateInterval(interval string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	s.startLocked(interval, 0)
}

func (s *Scheduler) Interval() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.interval <= 0 {
		return ""
	}
	return s.interval.String()
}

func (s *Scheduler) loop(d, settle time.Duration, stop chan struct{}) {
	began := time.Now().Round(0) // Round drops the clock that stops during sleep
	var tried time.Time
	note := func() {
		s.mu.Lock()
		if s.stop == stop { // else another schedule took over
			s.began, s.tried = began, tried
		}
		s.mu.Unlock()
	}
	note()
	for {
		now := time.Now().Round(0)
		wait := settle - now.Sub(began)
		if now.Before(began) {
			wait = 0 // the clock was set back
		}
		if due := s.dueIn(d, now, began, tried); due > wait {
			wait = due
		}
		if wait <= 0 {
			wait = s.holdOff(now)
		}
		if wait <= 0 {
			tried = now
			note()
			s.scanFn()
			continue
		}
		select {
		case <-time.After(min(wait, lookEvery)): // and see whether it still holds
		case <-stop:
			return
		}
		select {
		case <-stop:
			return
		default:
		}
	}
}

// Next is when a scan starts by itself, the quiet hours counted in; zero when
// none does. It is never in the past: one that is due starts in a moment.
func (s *Scheduler) Next() time.Time { return s.next(time.Now().Round(0)) }

func (s *Scheduler) next(now time.Time) time.Time {
	s.mu.Lock()
	d, began, tried, held := s.interval, s.began, s.tried, s.held
	s.mu.Unlock()
	if d <= 0 {
		return time.Time{}
	}
	if began.IsZero() {
		began = now
	}
	var quiet config.QuietHours
	if s.Quiet != nil {
		quiet = s.Quiet()
	}
	at := now
	if !quiet.In(now) {
		at = now.Add(max(0, s.dueIn(d, now, began, tried)))
		if held == heldUnchanged {
			if day := s.LastScan().Round(0).Add(atLeast); !day.After(now.Add(atLeast)) && day.After(at) {
				at = day
			}
		}
	}
	// A scan that would fall into the quiet hours, or skip their end, runs then.
	if end := quiet.LastEnd(at); end.After(now) {
		return end
	}
	if quiet.In(at) {
		return quiet.NextEnd(at)
	}
	return at
}

// WaitsForPower reports whether a scan is due that starts once the Mac is plugged in.
func (s *Scheduler) WaitsForPower() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running && s.interval > 0 && s.held == heldBattery
}

// Why a scan that is due hasn't started. It is kept for Next, which is asked every
// few seconds and must not look at drives itself: one that is gone makes it wait.
const (
	heldBattery   = "battery"
	heldUnchanged = "unchanged"
)

// atLeast is how often everything is looked at, whatever was told of changes.
const atLeast = 24 * time.Hour

// holdOff is for a scan that is due: how long before looking again, or 0 to scan.
func (s *Scheduler) holdOff(now time.Time) time.Duration {
	why := s.heldBy(now)
	s.mu.Lock()
	s.held = why
	s.mu.Unlock()
	if why != "" {
		return lookEvery
	}
	return 0
}

func (s *Scheduler) heldBy(now time.Time) string {
	if s.OnBattery != nil && s.OnBattery() {
		return heldBattery
	}
	if s.Unchanged != nil && s.LastScan != nil && s.Unchanged() {
		if age := now.Sub(s.LastScan().Round(0)); age >= 0 && age < atLeast {
			return heldUnchanged
		}
	}
	return ""
}

// dueIn is how long until the next scan. A time that is still to come was
// written while the clock was wrong and says nothing.
func (s *Scheduler) dueIn(d time.Duration, now, began, tried time.Time) time.Duration {
	var quiet config.QuietHours
	if s.Quiet != nil {
		quiet = s.Quiet()
	}
	if quiet.In(now) {
		return lookEvery // and look again then: they can be changed meanwhile
	}
	last := began // without LastScan it counts from the start
	if s.LastScan != nil {
		last = s.LastScan().Round(0)
	}
	if last.After(now) {
		last = time.Time{}
	}
	if tried.After(last) && !tried.After(now) {
		last = tried // a failed scan is tried again an interval later, not at once
	}
	if last.IsZero() || last.Before(quiet.LastEnd(now)) {
		return 0
	}
	return d - now.Sub(last)
}

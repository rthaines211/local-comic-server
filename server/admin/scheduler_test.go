package admin

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rthaines211/gutter-server/config"
)

func TestSchedulerStartStop(t *testing.T) {
	var count int64
	scanFn := func() { atomic.AddInt64(&count, 1) }

	sched := NewScheduler(scanFn)
	sched.Settle = 0
	sched.Start("100ms")
	time.Sleep(350 * time.Millisecond)
	sched.Stop()

	got := atomic.LoadInt64(&count)
	if got < 2 || got > 5 {
		t.Errorf("scan count = %d, expected 2-5 in 350ms at 100ms interval", got)
	}
}

func TestSchedulerManualOnly(t *testing.T) {
	var count int64
	scanFn := func() { atomic.AddInt64(&count, 1) }

	sched := NewScheduler(scanFn)
	sched.Start("")
	time.Sleep(200 * time.Millisecond)
	sched.Stop()

	if atomic.LoadInt64(&count) != 0 {
		t.Error("scheduler should not run scans with empty interval")
	}
}

func TestSchedulerUpdateInterval(t *testing.T) {
	var count int64
	scanFn := func() { atomic.AddInt64(&count, 1) }

	sched := NewScheduler(scanFn)
	sched.Start("")
	time.Sleep(150 * time.Millisecond)
	if atomic.LoadInt64(&count) != 0 {
		t.Fatal("should not scan in manual mode")
	}

	sched.UpdateInterval("100ms")
	time.Sleep(350 * time.Millisecond)
	sched.Stop()

	got := atomic.LoadInt64(&count)
	if got < 2 {
		t.Errorf("after switching to 100ms interval, got %d scans, expected >= 2", got)
	}
}

// scansIn starts a scheduler whose last good scan was at last, and tells how
// often it scans in the time given.
func scansIn(t *testing.T, interval string, last time.Time, good bool, wait time.Duration) int64 {
	t.Helper()
	var count, at atomic.Int64
	at.Store(last.UnixMilli())
	s := NewScheduler(func() {
		count.Add(1)
		if good {
			at.Store(time.Now().UnixMilli())
		}
	})
	s.Settle = 0
	s.LastScan = func() time.Time {
		if ms := at.Load(); ms > 0 {
			return time.UnixMilli(ms)
		}
		return time.Time{}
	}
	s.Start(interval)
	time.Sleep(wait)
	s.Stop()
	return count.Load()
}

func TestSchedulerScansAtStartWhenOverdue(t *testing.T) {
	day := 24 * time.Hour
	for _, c := range []struct {
		name     string
		interval string
		last     time.Time
		good     bool
		want     int64
	}{
		{"25 hours ago, daily", "24h", time.Now().Add(-25 * time.Hour), true, 1},
		{"an hour ago, daily", "24h", time.Now().Add(-time.Hour), true, 0},
		{"never", "24h", time.UnixMilli(0), true, 1},
		{"25 hours ago, by hand", "off", time.Now().Add(-25 * time.Hour), true, 0},
		{"overdue and it fails: not over and over", "24h", time.Now().Add(-25 * time.Hour), false, 1},
		{"in the future, the clock was wrong", "24h", time.Now().Add(300 * day), true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := scansIn(t, c.interval, c.last, c.good, 300*time.Millisecond); got != c.want {
				t.Errorf("scans = %d, want %d", got, c.want)
			}
		})
	}
}

func TestSchedulerWaitsToSettle(t *testing.T) {
	var count atomic.Int64
	s := NewScheduler(func() { count.Add(1) })
	s.LastScan = func() time.Time { return time.Time{} }
	if s.Settle <= 0 || s.Settle+lookEvery >= time.Minute {
		t.Errorf("an overdue scan starts after %v, want within a minute", s.Settle)
	}
	s.Settle = 200 * time.Millisecond
	s.Start("1h")
	time.Sleep(80 * time.Millisecond)
	if count.Load() != 0 {
		t.Error("scanned before the start had settled")
	}
	time.Sleep(300 * time.Millisecond)
	s.Stop()
	if count.Load() != 1 {
		t.Errorf("scans = %d, want 1", count.Load())
	}
}

func TestScanByHandIsStoredAsOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a := &Admin{Config: cfg}
	if err := a.setSchedule("off"); err != nil {
		t.Fatal(err)
	}
	if again, _ := config.Load(path); again.ScanInterval != "off" {
		t.Errorf("after a restart: %q, want off", again.ScanInterval)
	}
}

// No scan is due in the quiet hours, and one is right after them, whatever the
// interval.
func TestSchedulerQuietHours(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 5, day, hour, minute, 0, 0, time.Local) }
	const day = 24 * time.Hour
	quiet := config.ParseQuietHours("01:00-07:00")
	for _, c := range []struct {
		what             string
		interval         time.Duration
		last, tried, now time.Time
		least, most      time.Duration
	}{
		{"overdue in the quiet hours", time.Hour, at(1, 20, 0), time.Time{}, at(2, 3, 0), 1, lookEvery},
		{"never scanned, in the quiet hours", time.Hour, time.Time{}, time.Time{}, at(2, 3, 0), 1, lookEvery},
		{"right after them", time.Hour, at(2, 0, 50), time.Time{}, at(2, 7, 0), -day, 0},
		{"right after them, a long interval", 7 * day, at(2, 0, 50), time.Time{}, at(2, 7, 0), -day, 0},
		{"scanned since", time.Hour, at(2, 7, 1), time.Time{}, at(2, 7, 31), 30 * time.Minute, 30 * time.Minute},
		{"the one after them failed", time.Hour, at(2, 0, 50), at(2, 7, 0), at(2, 7, 10), 50 * time.Minute, 50 * time.Minute},
		{"by hand in the quiet hours", day, at(2, 3, 0), time.Time{}, at(2, 7, 0), -day, 0},
	} {
		s := NewScheduler(func() {})
		s.LastScan = func() time.Time { return c.last }
		s.Quiet = func() config.QuietHours { return quiet }
		if got := s.dueIn(c.interval, c.now, at(1, 0, 0), c.tried); got < c.least || got > c.most {
			t.Errorf("%s: due in %v", c.what, got)
		}
	}
}

func TestNextScan(t *testing.T) {
	day := func(h, m int) time.Time { return time.Date(2026, 12, 31, h, m, 0, 0, time.Local) }
	for _, c := range []struct {
		interval, quiet string
		now, last, want time.Time
	}{
		{"", "", day(12, 0), day(11, 0), time.Time{}},
		{"6h0m0s", "", day(12, 0), day(11, 0), day(17, 0)},
		{"6h0m0s", "", day(12, 0), day(2, 0), day(12, 0)},                              // due
		{"6h0m0s", "16:00-20:00", day(12, 0), day(11, 0), day(20, 0)},                  // it falls into them
		{"24h0m0s", "01:00-07:00", day(0, 30), day(0, 20), day(7, 0)},                  // one runs right after them
		{"30m0s", "23:00-07:00", day(23, 30), day(22, 50), day(7, 0).AddDate(0, 0, 1)}, // in them
		{"24h0m0s", "01:00-07:00", day(8, 0), day(7, 30), day(7, 0).AddDate(0, 0, 1)},  // before the day is over
		{"6h0m0s", "01:00-07:00", day(12, 0), day(12, 0).AddDate(1, 0, 0), day(12, 0)}, // a wrong clock
	} {
		s := NewScheduler(func() {})
		s.LastScan = func() time.Time { return c.last }
		s.Quiet = func() config.QuietHours { return config.ParseQuietHours(c.quiet) }
		s.interval, _ = time.ParseDuration(c.interval)
		if got := s.next(c.now); !got.Equal(c.want) {
			t.Errorf("%s %s at %s: %s, want %s", c.interval, c.quiet, c.now, got, c.want)
		}
	}
}

func TestSchedulerHoldsOff(t *testing.T) {
	now := time.Now()
	last := now.Add(-time.Hour)
	battery, unchanged := false, false
	s := NewScheduler(nil)
	s.LastScan = func() time.Time { return last }
	s.OnBattery = func() bool { return battery }
	s.Unchanged = func() bool { return unchanged }
	check := func(what string, scans bool) {
		t.Helper()
		if got := s.holdOff(now) == 0; got != scans {
			t.Errorf("%s: scans %v", what, got)
		}
	}
	check("plugged in", true)
	battery = true
	check("on battery", false)
	battery = false
	check("plugged in again", true)
	unchanged = true
	check("nothing changed", false)
	last = now.Add(-25 * time.Hour)
	check("nothing changed for a day", true)

	// What Next says of it.
	s.interval, s.running = 30*time.Minute, true
	last = now.Add(-time.Hour)
	check("nothing changed", false)
	if got := s.next(now); !got.Equal(last.Round(0).Add(atLeast)) {
		t.Errorf("next at %s", got)
	}
	battery = true
	check("on battery", false)
	if !s.WaitsForPower() {
		t.Error("doesn't say that it waits for power")
	}
	battery, unchanged = false, false
	check("plugged in", true)
	if got := s.next(now); s.WaitsForPower() || !got.Equal(now) {
		t.Errorf("next at %s", got)
	}
	unchanged = true
	last = now.Add(-25 * time.Hour)
	battery = true
	check("a day later, on battery", false)
}

// A scan that came due on battery starts once there is power.
func TestSchedulerCatchesUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var battery atomic.Bool
		battery.Store(true)
		scans := atomic.Int32{}
		s := NewScheduler(func() { scans.Add(1) })
		s.OnBattery = battery.Load
		s.Start("30m")
		time.Sleep(5 * time.Hour)
		if scans.Load() != 0 {
			t.Errorf("%d scans on battery", scans.Load())
		}
		battery.Store(false)
		time.Sleep(lookEvery + time.Second)
		if scans.Load() != 1 {
			t.Errorf("%d scans after plugging in", scans.Load())
		}
		s.Stop()
		time.Sleep(time.Minute)
	})
}

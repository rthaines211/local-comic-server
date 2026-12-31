package server

import (
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestChangeWatch(t *testing.T) {
	type rig struct {
		w     *ChangeWatch
		scans func() []time.Duration // when each scan began
	}
	start := func(on bool, scan func() bool) rig {
		began := time.Now()
		var mu sync.Mutex
		var at []time.Duration
		return rig{NewChangeWatch(func() bool {
			mu.Lock()
			at = append(at, time.Since(began))
			mu.Unlock()
			return scan()
		}, func() bool { return on }), func() []time.Duration {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(at)
		}}
	}
	yes := func() bool { return true }
	check := func(t *testing.T, r rig, want ...time.Duration) {
		t.Helper()
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if len(r.scans()) != len(want) {
			t.Fatalf("scans at %v, want %v", r.scans(), want)
		}
		for i := range want {
			if r.scans()[i] != want[i] {
				t.Fatalf("scans at %v, want %v", r.scans(), want)
			}
		}
	}

	t.Run("many changes, one scan once it is quiet", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := start(true, yes)
			for range 3 {
				r.w.Changed()
				time.Sleep(2 * time.Second)
			}
			check(t, r, 9*time.Second)
		})
	})
	t.Run("a copy that goes on isn't waited for without end", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := start(true, yes)
			for range 40 { // a change a second, the last one at 39 s
				r.w.Changed()
				time.Sleep(time.Second)
			}
			synctest.Wait()
			if got := r.scans()[0]; got != 30*time.Second {
				t.Fatalf("first scan after %v", got)
			}
			if len(r.scans()) != 1 {
				t.Fatalf("scans at %v", r.scans())
			}
			time.Sleep(time.Minute)
			synctest.Wait()
			if len(r.scans()) != 2 { // for what came after it
				t.Fatalf("scans at %v", r.scans())
			}
		})
	})
	t.Run("another scan is going on", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var n atomic.Int32
			r := start(true, func() bool { return n.Add(1) > 2 })
			r.w.Changed()
			check(t, r, 5*time.Second, 10*time.Second, 15*time.Second)
		})
	})
	t.Run("a slow scan is followed by a pause", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := start(true, func() bool { time.Sleep(20 * time.Second); return true })
			r.w.Changed()
			time.Sleep(10 * time.Second) // the scan is at it
			r.w.Changed()
			check(t, r, 5*time.Second, 105*time.Second) // 25 s + 4 x 20 s
		})
	})
	t.Run("only by hand", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := start(false, yes)
			r.w.Changed()
			check(t, r)
		})
	})
}

func TestHandleLibraryChanged(t *testing.T) {
	w := httptest.NewRecorder()
	(&Server{}).HandleLibraryChanged(w, httptest.NewRequest("POST", "/library/changed", nil))
	if w.Code != 202 {
		t.Fatal(w.Code)
	}
}

func TestChangeWatchUnseen(t *testing.T) {
	w := NewChangeWatch(func() bool { return true }, func() bool { return false })
	if !w.Unseen() {
		t.Error("what changed before the start is seen")
	}
	ended := w.Scanning()
	if ended(true); w.Unseen() {
		t.Error("a scan saw nothing")
	}
	if ended = w.Scanning(); true {
		ended(false)
	}
	if !w.Unseen() {
		t.Error("a failed scan saw it all")
	}
	ended = w.Scanning()
	w.Changed() // also while scans are by hand, or in quiet hours
	if ended(true); !w.Unseen() {
		t.Error("a change during a scan is seen")
	}
}

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// GET /library/events stays open and says when the library changed, so that a
// device can sync at once. It says no more than that: what changed is in /sync.
//
// It looks at the library itself, so it also hears of a match, typed details
// or a series that was hidden, not only of scans. Reading places don't count:
// every page turned would have all other devices sync.

// Variables, so that tests needn't wait.
var (
	eventsLook = time.Second
	eventsPing = 20 * time.Second
	// A scan changes the library all the time. Meanwhile devices hear of it only
	// so often.
	eventsGapScanning = 10 * time.Second
	// What changed within this second may change again in it, and that wouldn't
	// show: times are kept in seconds. So wait a little for quiet.
	eventsSettle = 4 * time.Second
)

// libraryLook keeps the last look at the library for all open streams.
type libraryLook struct {
	mu      sync.Mutex
	at      time.Time
	version string
	fresh   bool
}

// libraryVersion stands for what readers see of the library. fresh says that it
// changed in this very second.
func (s *Server) libraryVersion() (version string, fresh bool, err error) {
	l := &s.look
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); l.version == "" || now.Sub(l.at) >= eventsLook {
		v, newest, err := s.Store.LibraryVersion()
		if err != nil {
			return "", false, err
		}
		l.at, l.version, l.fresh = now, v, newest >= now.Unix()
	}
	return l.version, l.fresh, nil
}

// HandleLibraryEvents sends the version at once and then each new one. A device
// that comes back compares it with the last it had, and syncs when it is another.
func (s *Server) HandleLibraryEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeInternalError(w, fmt.Errorf("response writer is not a flusher"))
		return
	}
	version, _, err := s.libraryVersion()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // a proxy passes it on at once
	rc := http.NewResponseController(w)
	write := func(frame string) bool {
		// A device that is gone can't hold this up for long. Writers without a
		// connection (tests) have no deadline.
		_ = rc.SetWriteDeadline(time.Now().Add(eventsPing + 10*time.Second))
		if _, err := fmt.Fprint(w, frame); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	send := func(v string) bool {
		b, _ := json.Marshal(map[string]string{"version": v})
		return write("event: library\ndata: " + string(b) + "\n\n")
	}
	if !send(version) {
		return
	}
	sent, last := version, time.Now()
	var since time.Time // when it was first seen to differ
	look, ping := time.NewTicker(eventsLook), time.NewTicker(eventsPing)
	defer look.Stop()
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if !write(": ping\n\n") {
				return
			}
		case <-look.C:
			v, fresh, err := s.libraryVersion()
			if err != nil {
				continue // busy, or about to stop
			}
			if fresh {
				v += "+" // another one follows when the second is over
			}
			now := time.Now()
			if v == sent {
				since = time.Time{}
				continue
			}
			if since.IsZero() {
				since = now
			}
			if fresh && now.Sub(since) < eventsSettle {
				continue
			}
			if s.scanning() && now.Sub(last) < eventsGapScanning {
				continue
			}
			if !send(v) {
				return
			}
			sent, last, since = v, now, time.Time{}
		}
	}
}

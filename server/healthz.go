package server

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// HandleHealthz reports liveness including media-mount health. A stale bind
// mount (macOS Docker + external drive) leaves HTTP and the DB fully working
// while every file read fails — the status-endpoint healthcheck never caught
// that, so autoheal never restarted the container.
func (s *Server) HandleHealthz(w http.ResponseWriter, r *http.Request) {
	for _, dir := range s.chosenDirs() {
		if store.RootOffline(dir) {
			continue // known to be away: restarting the server won't bring it back
		}
		if s.quiet() {
			continue // asking, every half minute in Docker, would keep its drive awake
		}
		if err := folderAnswers(dir); err != nil {
			// Anyone can ask this page, so which folder and why are for the log.
			if _, told := s.healthTold.Swap(dir, true); !told {
				log.Printf("healthz: can't read the comics folder %s: %v", dir, err)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintln(w, "media root unreadable: one of the comics folders can't be read, see the log")
			s.writeServerID(w)
			return
		}
		s.healthTold.Delete(dir)
	}
	if s.Store != nil {
		var one int
		if err := s.Store.DB().QueryRow("SELECT 1").Scan(&one); err != nil {
			log.Printf("healthz: the library can't be read: %v", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintln(w, "db unavailable: the library can't be read, see the log")
			return
		}
	}
	// Status lines are informational: a stale scan or a failed writeback
	// must not flip the status, or the watcher would page "server down".
	fmt.Fprintln(w, "ok")
	fmt.Fprintf(w, "version: %s\n", admin.Version)
	fmt.Fprintln(w, "capabilities: nested_series, sources, multi_root, admin_api, events, page_manifest, page_thumbnails, devices_seen, search, device_keys, connect_code, library_events, lending")
	s.writeServerID(w)
	if s.Admin != nil && s.Admin.ScanState != nil {
		last := "none since start"
		if t := s.Admin.ScanState.Snapshot().LastScanAt; !t.IsZero() {
			last = t.Format(time.RFC3339)
		}
		fmt.Fprintf(w, "last_scan: %s\n", last)
	}
	if s.Store != nil {
		if counts, err := s.Store.CountWritebackByStatus(); err == nil {
			fmt.Fprintf(w, "writeback_errors: %d\n", counts["error"])
		}
	}
}

// writeServerID says which LCS this is, so that SpinRack knows it at a new
// address and keeps what it saved from it.
func (s *Server) writeServerID(w http.ResponseWriter) {
	if s.Store == nil {
		return
	}
	if id, err := s.Store.ServerID(); err == nil {
		fmt.Fprintf(w, "server_id: %s\n", id)
	}
}

// healthWait is how long a health check waits for a comics folder. A var for tests.
var healthWait = 3 * time.Second

var (
	healthMu     sync.Mutex
	healthAsking = map[string]*folderAsk{} // folders that haven't answered yet
	readFolder   = os.ReadDir              // a var for tests
)

type folderAsk struct {
	done chan struct{}
	err  error // once done is closed
}

// folderAnswers reads the folder, and gives up on one that hangs: the check has to
// say which LCS this is all the same. One that hasn't answered isn't asked again
// until it has, because each question holds on to a thread.
func folderAnswers(dir string) error {
	healthMu.Lock()
	a := healthAsking[dir]
	if a == nil {
		a = &folderAsk{done: make(chan struct{})}
		healthAsking[dir] = a
		read := readFolder
		go func() {
			_, a.err = read(dir)
			healthMu.Lock()
			delete(healthAsking, dir)
			healthMu.Unlock()
			close(a.done)
		}()
	}
	healthMu.Unlock()
	select {
	case <-a.done:
		return a.err
	case <-time.After(healthWait):
		return errDriveStuck
	}
}

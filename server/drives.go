package server

import (
	"context"
	"errors"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// A network drive that stops answering doesn't fail: whoever reads from it waits,
// possibly for good. So a request about a comic doesn't wait blindly. When it
// takes long, its drive is asked for something small. One that is only slow
// answers that, and the request goes on for as long as it needs; one that
// doesn't is stuck, and the device is told.
//
// Asking a stuck drive leaves a goroutine and a thread waiting, and shelves ask
// for hundreds of covers. So each drive is asked by one at a time, and until
// that one has its answer nobody else goes to it.

// Vars for tests. Together they stay under 20 seconds.
var (
	driveAskAfter   = 8 * time.Second // how long a request takes before its drive is asked
	driveAnswerTime = 9 * time.Second // how long a drive has to answer; a sleeping disk needs a while
	driveQuickTime  = 500 * time.Millisecond
)

// writeStall is how long a device may take in nothing before its answer ends.
const writeStall = 5 * time.Minute

var errDriveStuck = errors.New("its drive isn't responding")

type driveAsk struct {
	since time.Time
	done  chan struct{} // closed when the drive has answered
}

var (
	driveMu   sync.Mutex
	driveAsks = map[string]*driveAsk{} // the drives being asked now
)

// driveOf is the library folder or the share inside it that path is on.
func (s *Server) driveOf(path string) string {
	drive, ok := store.RootOf(path)
	if !ok {
		drive = filepath.Dir(path)
		for _, root := range s.comicDirs() {
			if inside(path, root) {
				drive = filepath.Clean(root)
			}
		}
	}
	if s.Store != nil {
		mounts, _ := s.Store.InnerMounts()
		for _, m := range mounts {
			if inside(path, m) && len(m) > len(drive) {
				drive = m
			}
		}
	}
	return drive
}

// askDrive asks the drive that path is on for a bit of it, unless it is being
// asked already.
func (s *Server) askDrive(path string) *driveAsk {
	drive := s.driveOf(path)
	driveMu.Lock()
	defer driveMu.Unlock()
	if a := driveAsks[drive]; a != nil {
		return a
	}
	limit := driveAnswerTime
	a := &driveAsk{since: time.Now(), done: make(chan struct{})}
	driveAsks[drive] = a
	go func() {
		readABit(path)
		driveMu.Lock()
		delete(driveAsks, drive)
		driveMu.Unlock()
		if took := time.Since(a.since); took > limit {
			log.Printf("drives: %s answers again, after %s", drive, took.Round(time.Second))
		}
		close(a.done)
	}()
	return a
}

// beingAsked returns the question that path's drive hasn't answered yet, or nil.
func (s *Server) beingAsked(path string) *driveAsk {
	driveMu.Lock()
	none := len(driveAsks) == 0
	driveMu.Unlock()
	if none {
		return nil // nearly always, and spares a look in the database
	}
	drive := s.driveOf(path)
	driveMu.Lock()
	defer driveMu.Unlock()
	return driveAsks[drive]
}

// driveStuck reports whether path is on a drive that doesn't answer.
func (s *Server) driveStuck(path string) bool {
	a := s.beingAsked(path)
	return a != nil && time.Since(a.since) >= driveAnswerTime
}

// readABit reads a little from a few places in the file, because what was read
// before is in memory and says nothing. An error is an answer too.
func readABit(path string) {
	f, err := os.Open(path)
	if err != nil {
		os.ReadDir(filepath.Dir(path))
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return
	}
	buf := make([]byte, 4<<10)
	for range 3 {
		if _, err := f.ReadAt(buf, rand.Int64N(fi.Size())); err != nil && err != io.EOF {
			return
		}
	}
}

// comicPlaces is where the comic can be, without a look at the disk: where the
// library lists it, or for one it doesn't list, in any of its folders.
func (s *Server) comicPlaces(id string) []string {
	relPath, err := idToPath(id)
	if err != nil {
		return nil
	}
	cleaned := filepath.Clean(relPath)
	if !staysInside(cleaned) {
		return nil
	}
	if listed := s.listedPath(id, filepath.Base(cleaned)); listed != "" {
		return []string{listed}
	}
	var out []string
	for _, root := range s.comicDirs() {
		if !store.RootOffline(root) {
			out = append(out, filepath.Join(root, cleaned))
		}
	}
	return out
}

func (s *Server) comicOfRequest(r *http.Request) []string { return s.comicPlaces(r.PathValue("id")) }

func (s *Server) firstOfSeries(r *http.Request) []string {
	if s.Store == nil {
		return nil
	}
	sr, err := s.Store.GetSeries(r.PathValue("id"))
	if err != nil || sr.CoverPath == "" {
		return nil
	}
	return s.comicPlaces(pathToID(filepath.ToSlash(sr.CoverPath)))
}

// minding has h answer within 20 seconds when the drive it needs is stuck.
// places says which files it is about. It is also for large answers: the time
// limit of the whole server ends one after five minutes, however well it goes,
// and here only when the device has stopped taking it in.
func (s *Server) minding(places func(*http.Request) []string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		mw := &mindedWriter{w: w, header: w.Header().Clone(), begun: make(chan struct{})}
		if mw.header == nil {
			mw.header = http.Header{}
		}
		ended := make(chan any, 1)
		go func() {
			defer func() {
				p := recover()
				if p != nil && p != http.ErrAbortHandler {
					log.Printf("panic answering %s: %v\n%s", namedBy(r.Pattern, r), p, debug.Stack())
					p = http.ErrAbortHandler
				}
				ended <- p
			}()
			h(mw, r.WithContext(ctx))
			mw.WriteHeader(http.StatusOK) // when it had nothing to say
		}()
		finish := func(p any) {
			if p != nil {
				panic(p)
			}
		}
		for {
			timer := time.NewTimer(driveAskAfter)
			select {
			case p := <-ended:
				timer.Stop()
				finish(p)
				return
			case <-mw.begun:
				timer.Stop()
				finish(<-ended)
				return
			case <-r.Context().Done():
				timer.Stop()
				if !mw.giveUp() {
					finish(<-ended)
				}
				return
			case <-timer.C:
			}
			if !s.stuckNow(places(r), mw.begun) || !mw.giveUp() {
				continue
			}
			log.Printf("drives: %s: %v", namedBy(r.Pattern, r), errDriveStuck)
			writeStuck(w)
			return
		}
	}
}

// stuckNow asks the drives of paths, and reports whether one of them doesn't
// answer in time. It returns early when begun is closed.
func (s *Server) stuckNow(paths []string, begun <-chan struct{}) bool {
	timer := time.NewTimer(driveAnswerTime)
	defer timer.Stop()
	for _, path := range paths {
		select {
		case <-s.askDrive(path).done:
		case <-begun:
			return false
		case <-timer.C:
			return true
		}
	}
	return false
}

func writeStuck(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "10")
	writeProblem(w, http.StatusServiceUnavailable, driveStuck, "")
}

// mindedWriter is the writer of a handler that may be given up on. Until its
// answer begins, nothing it does shows.
type mindedWriter struct {
	w      http.ResponseWriter
	header http.Header
	begun  chan struct{} // closed when the answer begins

	mu       sync.Mutex
	gaveUp   bool
	began    bool
	deadline time.Time // when it was last put off
}

func (m *mindedWriter) Header() http.Header { return m.header }

func (m *mindedWriter) WriteHeader(code int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gaveUp || m.began {
		return
	}
	m.began = true
	to := m.w.Header()
	clear(to)
	for k, v := range m.header {
		to[k] = v
	}
	close(m.begun)
	m.putOff()
	m.w.WriteHeader(code)
}

func (m *mindedWriter) Write(b []byte) (int, error) {
	m.WriteHeader(http.StatusOK)
	m.mu.Lock()
	gaveUp := m.gaveUp
	m.mu.Unlock()
	if gaveUp {
		return 0, http.ErrHandlerTimeout
	}
	m.putOff() // from here on the handler has the writer to itself
	return m.w.Write(b)
}

// putOff gives the device writeStall from now for what is written next.
func (m *mindedWriter) putOff() {
	if now := time.Now(); now.Sub(m.deadline) > writeStall/20 {
		m.deadline = now
		_ = http.NewResponseController(m.w).SetWriteDeadline(now.Add(writeStall)) // only a test's writer can't
	}
}

// giveUp ends the handler's say, unless its answer has begun.
func (m *mindedWriter) giveUp() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.began {
		return false
	}
	m.gaveUp = true
	return true
}

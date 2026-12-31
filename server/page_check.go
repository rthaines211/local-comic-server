package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// A scan reads the start of each comic. A check of every page reads all of them
// to the end, which takes hours for a large library, so it runs only when someone
// asks for it. It reads one comic at a time, changes none, and gives way to a scan
// and to people who read. When it is stopped, the next one goes on from there.

// pageCheck is the check that is on.
type pageCheck struct {
	mu      sync.Mutex
	stop    context.CancelFunc // nil when none is on
	ended   chan struct{}
	comic   string // the path of the one being read
	waiting string // what for: "scan", "reading" or "quiet_hours"
	skipped int    // comics that couldn't be read now, in this run
}

// How often a waiting check looks whether it can go on; a var for tests.
var pageCheckPause = 2 * time.Second

// PageCheckStatus is what GET /library/check answers.
type PageCheckStatus struct {
	State      string `json:"state"`                 // "never", "running", "waiting", "stopped" or "done"
	WaitingFor string `json:"waiting_for,omitempty"` // "scan", "reading" or "quiet_hours"
	Comic      string `json:"comic,omitempty"`       // the path of the one being read
	Checked    int    `json:"checked"`
	Total      int    `json:"total"`
	// Comics that couldn't be read now, because their drive isn't connected for
	// example. The next check reads them.
	Skipped    int    `json:"skipped"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

func (s *Server) pageCheckStatus() (out PageCheckStatus, err error) {
	run, err := s.Store.PageCheckRun()
	if err != nil {
		return out, err
	}
	c := &s.pageCheck
	c.mu.Lock()
	defer c.mu.Unlock()
	out = PageCheckStatus{State: "never", Checked: run.Checked, Total: run.Total}
	switch {
	case c.stop != nil && c.waiting != "":
		out.State, out.WaitingFor = "waiting", c.waiting
	case c.stop != nil:
		out.State, out.Comic = "running", c.comic
	case !run.Finished.IsZero():
		out.State, out.FinishedAt = "done", run.Finished.UTC().Format(time.RFC3339)
	case !run.Started.IsZero():
		out.State = "stopped"
	}
	if out.Skipped = c.skipped; out.State == "done" {
		out.Skipped = max(0, run.Total-run.Checked) // also after a restart
	}
	if !run.Started.IsZero() {
		out.StartedAt = run.Started.UTC().Format(time.RFC3339)
	}
	return out, nil
}

func (s *Server) writePageCheck(w http.ResponseWriter, status int) {
	out, err := s.pageCheckStatus()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out)
}

// HandlePageCheck serves GET /library/check. What the check finds is in
// unreadable_comics of the scan status.
func (s *Server) HandlePageCheck(w http.ResponseWriter, r *http.Request) {
	s.writePageCheck(w, http.StatusOK)
}

// HandleStartPageCheck serves POST /library/check: it starts a check, or goes on
// with one that was stopped. Asking again while one is on changes nothing.
func (s *Server) HandleStartPageCheck(w http.ResponseWriter, r *http.Request) {
	c := &s.pageCheck
	c.mu.Lock()
	if c.stop == nil {
		if err := s.Store.StartPageCheck(); err != nil {
			c.mu.Unlock()
			writeInternalError(w, err)
			return
		}
		ctx, stop := context.WithCancel(context.Background())
		c.stop, c.ended, c.skipped, c.comic, c.waiting = stop, make(chan struct{}), 0, "", ""
		go s.checkPages(ctx)
	}
	c.mu.Unlock()
	s.writePageCheck(w, http.StatusAccepted)
}

// HandleStopPageCheck serves DELETE /library/check. It answers once no file is
// read any more, so that a drive can be ejected then.
func (s *Server) HandleStopPageCheck(w http.ResponseWriter, r *http.Request) {
	c := &s.pageCheck
	c.mu.Lock()
	stop, ended := c.stop, c.ended
	c.mu.Unlock()
	if stop != nil {
		stop()
		select {
		case <-ended:
		case <-time.After(10 * time.Second): // a drive that doesn't answer
		case <-r.Context().Done():
		}
	}
	s.writePageCheck(w, http.StatusOK)
}

func (s *Server) checkPages(ctx context.Context) {
	c := &s.pageCheck
	defer func() {
		c.mu.Lock()
		c.stop()
		c.stop = nil
		close(c.ended)
		c.mu.Unlock()
	}()
	comics, err := s.Store.ListUncheckedComics()
	if err != nil {
		log.Printf("page check: %v", err)
		return
	}
	log.Printf("page check: reading %d comics", len(comics))
	bad := 0
	for _, comic := range comics {
		if !s.waitToCheck(ctx) {
			log.Printf("page check: stopped")
			return
		}
		c.mu.Lock()
		c.comic = comic.Path
		c.mu.Unlock()
		found, ok := s.checkComic(ctx, comic.Path)
		if ctx.Err() != nil {
			log.Printf("page check: stopped")
			return
		}
		if !ok {
			c.mu.Lock()
			c.skipped++
			c.mu.Unlock()
			continue
		}
		if found.Problem != "" {
			bad++
			log.Printf("page check: %s: %s, pages %v", comic.Path, found.Problem, found.Damaged)
		}
		if err := s.Store.SavePageCheck(comic.ID, found); err != nil {
			log.Printf("page check: %v", err)
			return
		}
	}
	if err := s.Store.FinishPageCheck(); err != nil {
		log.Printf("page check: %v", err)
		return
	}
	log.Printf("page check: done, %d of %d comics have something wrong", bad, len(comics))
}

// waitToCheck waits while the library is scanned, someone reads or it is quiet
// hours, and is false when the check was stopped.
func (s *Server) waitToCheck(ctx context.Context) bool {
	c := &s.pageCheck
	for {
		what := ""
		if s.RecentlyActive() {
			what = "reading"
		} else if s.Admin != nil && s.Admin.ScanState != nil && (s.Admin.ScanState.IsScanning() || s.Admin.ScanState.IsPipelineRunning()) {
			what = "scan"
		} else if s.quiet() {
			what = "quiet_hours"
		}
		c.mu.Lock()
		c.waiting = what
		c.mu.Unlock()
		if what == "" {
			return ctx.Err() == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(pageCheckPause):
		}
	}
}

// checkComic reads the comic at path. It is false when nothing can be said about
// it now: its drive is away, or it changed while it was read.
func (s *Server) checkComic(ctx context.Context, path string) (out store.PageCheck, ok bool) {
	stamp := statStamp(path)
	if stamp == (store.FileStamp{}) || s.away(filepath.Dir(path)) {
		return out, false
	}
	found, code, ok := checkOnce(ctx, path)
	if ok && code != "" {
		// Only what goes wrong twice is told: a share can hand over nonsense once.
		again, second, ok := checkOnce(ctx, path)
		switch {
		case !ok:
			return out, false
		case found.Pages > 0 && again.Pages > 0: // it opened both times
			found = found.Same(again)
			code = codeOf(found)
		case code != second:
			return out, false
		}
	}
	if !ok || statStamp(path) != stamp {
		return out, false
	}
	return store.PageCheck{FileStamp: stamp, Pages: found.Pages, Damaged: found.Damaged, Problem: code}, true
}

func codeOf(c archive.PageCheck) string {
	switch {
	case c.Cut:
		return archive.Incomplete
	case len(c.Damaged) > 0:
		return damagedPages
	}
	return ""
}

func checkOnce(ctx context.Context, path string) (found archive.PageCheck, code string, ok bool) {
	found, err := archive.CheckPages(ctx, path)
	if err == nil {
		return found, codeOf(found), true
	}
	if ctx.Err() != nil {
		return found, "", false
	}
	if _, serr := os.Stat(path); serr == nil && errors.Is(err, syscall.EIO) {
		return found, driveError, true // the drive is there, and can't read this
	}
	switch code := whyNot(path, err); code {
	case "", driveAway, driveStuck, missing, noAccess, diskFull, whyInCloud, archive.Slow:
		log.Printf("page check: couldn't read %s: %v", path, err)
		return found, "", false
	default:
		return found, code, true
	}
}

// withPages is an entry of the list of comics with something wrong, with what
// reading every page found.
func withPages(c store.UnreadableComic, found store.CheckedComic) admin.UnreadableComic {
	out := admin.UnreadableComic{ID: c.ID, SeriesID: c.SeriesID, Path: c.Path, Code: c.Problem}
	if len(found.Damaged) == 0 {
		return out
	}
	for _, p := range found.Damaged[:min(len(found.Damaged), admin.MaxUnreadable)] {
		out.DamagedPages = append(out.DamagedPages, p+1)
	}
	which := pageList(found.Damaged, found.Pages)
	if c.Problem == damagedPages {
		out.Text = which + " Replace this comic with a good copy."
	} else {
		out.Text = problemText(c.Problem, c.Path) + " " + which
	}
	return out
}

// pageList is "Pages 3, 5 to 9 and 12 of 24 are damaged.", with pages from 0.
func pageList(pages []int, of int) string {
	if len(pages) == 1 {
		return fmt.Sprintf("Page %d of %d is damaged.", pages[0]+1, of)
	}
	const most = 8
	var parts []string
	told := 0
	for i := 0; i < len(pages) && len(parts) < most; {
		end := i
		for end+1 < len(pages) && pages[end+1] == pages[end]+1 {
			end++
		}
		if end-i < 2 {
			end = i
			parts = append(parts, strconv.Itoa(pages[i]+1))
		} else {
			parts = append(parts, fmt.Sprintf("%d to %d", pages[i]+1, pages[end]+1))
		}
		told += end - i + 1
		i = end + 1
	}
	last := parts[len(parts)-1]
	parts = parts[:len(parts)-1]
	if left := len(pages) - told; left > 0 {
		parts, last = append(parts, last), fmt.Sprintf("%d more", left)
	}
	if len(parts) == 0 {
		return fmt.Sprintf("Pages %s of %d are damaged.", last, of)
	}
	return fmt.Sprintf("Pages %s and %s of %d are damaged.", strings.Join(parts, ", "), last, of)
}

package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// A scan of one comics folder reads that one and leaves the others alone, as if
// their drives were away. Like the scan of one series it is for the plain case,
// comics that came in or changed: when a comic is gone, or came from another
// folder, only a look at the whole library can tell what happened.

// folderAlone says why scanning just root isn't enough; nil when it is.
func folderAlone(st *store.Store, root string, seen fileSizes) error {
	all, err := st.ListSeries()
	if err != nil {
		return err
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return err
	}
	listed := map[string]bool{}
	elsewhere := map[int64][]string{} // comics of the other folders, by size
	for _, s := range all {
		for _, iss := range issues[s.ID] {
			path := filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename)
			at, _ := store.RootOf(path)
			switch _, there := seen[comicKey(path)]; {
			case at == root && !there:
				return fmt.Errorf("%s isn't there any more", path)
			case at == root:
				listed[comicKey(path)] = true
			case iss.Size > 0 && !store.RootOffline(at):
				elsewhere[iss.Size] = append(elsewhere[iss.Size], path)
			}
		}
	}
	for key, size := range seen {
		if listed[key] {
			continue
		}
		for _, other := range elsewhere[size] {
			if _, err := os.Stat(other); err != nil {
				return fmt.Errorf("%s can be %s, moved", key, other)
			}
		}
	}
	return nil
}

// spreads reports whether something new in e belongs to a series that also has
// comics in a folder this scan doesn't read.
func spreads(st *store.Store, id string, e seriesEntry, protected func(*store.Series) bool) (bool, error) {
	s, err := st.GetSeries(id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil || !protected(s) {
		return false, err
	}
	stored, err := st.ListIssues(id)
	if err != nil {
		return false, err
	}
	has := map[string]bool{}
	for _, iss := range stored {
		has[iss.ID] = true
	}
	return slices.ContainsFunc(e.files(quietly), func(f comicFile) bool { return !has[f.id()] }), nil
}

// RescanFolder scans one comics folder, or the whole library when that isn't
// enough, and notes in ss how it went.
func RescanFolder(comicDirs []string, st *store.Store, coverDir string, ss *admin.ScanState, folder string) error {
	out := admin.FolderScan{Path: folder, Failed: true}
	defer func() { ss.SetFolderScan(out) }()
	before, err := comicIDs(st)
	if err != nil {
		return err
	}
	err = errWholeScan
	if !ss.LastScan().IsZero() { // the first scan notes things about all of it
		err = scanLibrary(comicDirs, st, coverDir, ss, nil, filepath.Clean(folder))
	}
	if errors.Is(err, errWholeScan) {
		out.WholeLibrary = true
		err = ScanLibrary(comicDirs, st, coverDir, ss)
	}
	out.Stopped = errors.Is(err, ErrScanStopped)
	if err != nil && !out.Stopped {
		return err
	}
	after, cerr := comicIDs(st)
	if cerr != nil {
		return cerr
	}
	out.Failed = false
	for id := range after {
		if !before[id] {
			out.NewIssues++
		}
	}
	return err
}

// servedFolder is the comics folder with this path, as the list has it.
func (s *Server) servedFolder(path string) (string, bool) {
	for _, dir := range s.comicDirs() {
		if strings.EqualFold(filepath.Clean(dir), filepath.Clean(path)) {
			return dir, true
		}
	}
	return "", false
}

// refreshFolder serves POST /library/refresh?folder=. An LCS from before it
// scans everything then, which finds the same comics.
func (s *Server) refreshFolder(w http.ResponseWriter, path string) {
	dir, ok := s.servedFolder(path)
	switch {
	case !ok:
		writeJSONError(w, http.StatusNotFound, "that isn't one of the comics folders")
	case store.RootOffline(dir):
		writeJSONError(w, http.StatusServiceUnavailable, problemText(driveAway, dir))
	case s.RescanFolder == nil:
		writeJSONError(w, http.StatusServiceUnavailable, "scanning isn't set up")
	case !s.RescanFolder(dir):
		writeJSONError(w, http.StatusConflict, "scan already in progress")
	default:
		log.Printf("scanning %s", dir)
		w.WriteHeader(http.StatusAccepted)
	}
}

// ErrScanStopped ends a scan because someone asked for that. The series it was
// through with are in the library, and none was removed.
var ErrScanStopped = errors.New("scanner: stopped by the user")

// scanStopping asks the scan that is going on to stop. It is taken back when the
// next one begins.
var scanStopping atomic.Bool

// cutShort is why the scan that is going on has to end early; nil when it hasn't.
func cutShort() error {
	switch {
	case foldersChanging.Load():
		return ErrFoldersChanged
	case scanStopping.Load():
		return ErrScanStopped
	}
	return nil
}

// HandleStopScan serves DELETE /library/refresh: 202 when the scan is told, which
// ends at the comic it is reading, 409 when there is none.
func (s *Server) HandleStopScan(w http.ResponseWriter, r *http.Request) {
	if s.Admin == nil || s.Admin.ScanState == nil || !s.Admin.ScanState.IsScanning() {
		writeJSONError(w, http.StatusConflict, "no scan is running")
		return
	}
	log.Print("scan: asked to stop")
	scanStopping.Store(true)
	w.WriteHeader(http.StatusAccepted)
}

package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// A scan of one series goes through its own folders only, and touches nothing
// else. It is for the plain case: new comics came into those folders, or files
// in them changed. When something is gone, moved, or came in a new folder, only
// a look at the whole library can tell what happened, so that is what it does
// then: nothing is lost by scanning just one.

var errWholeScan = errors.New("scanner: one series isn't enough")

// seriesOnly is the series a scan is limited to. A nil one is no limit.
type seriesOnly struct {
	series string // id
	folder string
	own    map[string]bool // its folders, by comicKey
	places []string        // the same, as paths
	issues []string        // the paths of its comics
}

// find looks up where the series is. The error says why it can't be scanned alone.
func (r *seriesOnly) find(st *store.Store) error {
	s, err := st.GetSeries(r.series)
	if err != nil {
		return err
	}
	if store.IsLoose(s.FolderPath) {
		return errors.New("its comics share a folder with other series")
	}
	issues, err := st.ListIssues(r.series)
	if err != nil {
		return err
	}
	r.folder, r.own, r.places = s.FolderPath, map[string]bool{}, nil
	add := func(dir string) {
		if key := comicKey(dir); !r.own[key] {
			r.own[key] = true
			r.places = append(r.places, dir)
		}
	}
	add(s.FolderPath)
	for _, iss := range issues {
		dir := store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root)
		add(dir)
		r.issues = append(r.issues, filepath.Join(dir, iss.Filename))
	}
	if slices.ContainsFunc(store.LibraryRoots(), func(root string) bool { return r.own[comicKey(root)] }) {
		return errors.New("its comics share a folder with other series")
	}
	return nil
}

// has reports whether dir is one of the series' folders, or in one.
func (r *seriesOnly) has(dir string) bool {
	return r == nil || slices.ContainsFunc(r.places, func(p string) bool { return inside(dir, p) })
}

// near is has, and the folders on the way there.
func (r *seriesOnly) near(dir string) bool {
	return r.has(dir) || slices.ContainsFunc(r.places, func(p string) bool { return inside(p, dir) })
}

// entries is what the walk found of the series itself. The error says what makes
// a look at the whole library necessary.
func (r *seriesOnly) entries(st *store.Store, found []seriesEntry, seen fileSizes) ([]seriesEntry, error) {
	listed := map[string]bool{} // comics of the series, by comicKey
	for _, path := range r.issues {
		key := comicKey(path)
		if _, there := seen[key]; !there {
			return nil, fmt.Errorf("%s isn't there any more", path)
		}
		listed[key] = true
	}
	all, err := st.ListSeries()
	if err != nil {
		return nil, err
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return nil, err
	}
	others := map[string]bool{}    // folders of other series, by comicKey
	bySize := map[int64][]string{} // their comics
	for _, s := range all {
		if s.ID == r.series {
			continue
		}
		for _, iss := range issues[s.ID] {
			dir := store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root)
			others[comicKey(dir)] = true
			if iss.Size > 0 {
				bySize[iss.Size] = append(bySize[iss.Size], filepath.Join(dir, iss.Filename))
			}
		}
	}
	var out []seriesEntry
	for _, e := range found {
		key := comicKey(e.dir)
		switch {
		case r.own[key] && others[key]:
			return nil, fmt.Errorf("%s has comics of another series too", e.dir)
		case others[key]:
			continue
		case !r.own[key]:
			return nil, fmt.Errorf("%s is new", e.dir)
		}
		for _, c := range e.comics {
			path := filepath.Join(e.dir, c)
			if key := comicKey(path); !listed[key] {
				for _, other := range bySize[seen[key]] {
					if _, err := os.Stat(other); err != nil {
						return nil, fmt.Errorf("%s can be %s, moved", path, other)
					}
				}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// finish reads what is new in the files, and notes which ones aren't listed.
func (r *seriesOnly) finish(st *store.Store, leftOut []store.LeftOut) {
	enough := time.Now().Add(scanDetailsTime)
	if err := readDetails(st, readsAtOnce, func() bool { return time.Now().After(enough) || foldersChanging.Load() }); err != nil {
		log.Printf("scanner: reading titles and dates: %v", err)
	}
	if err := st.SaveLeftOut(leftOut, func(path string) bool { return !r.own[comicKey(path)] && !r.own[comicKey(filepath.Dir(path))] }); err != nil {
		log.Printf("scanner: noting what isn't listed: %v", err)
	}
}

// RescanSeries scans one series, or the whole library when that isn't enough,
// and notes in ss what it found.
func RescanSeries(comicDirs []string, st *store.Store, coverDir string, ss *admin.ScanState, id string) error {
	comics := func() (map[string]bool, error) {
		issues, err := st.ListIssues(id)
		ids := map[string]bool{}
		for _, iss := range issues {
			ids[iss.ID] = true
		}
		return ids, err
	}
	out := admin.SeriesScan{SeriesID: id, Failed: true}
	defer func() { ss.SetSeriesScan(out) }()
	before, err := comics()
	if err != nil {
		return err
	}
	err = scanLibrary(comicDirs, st, coverDir, ss, &seriesOnly{series: id})
	if errors.Is(err, errWholeScan) {
		out.WholeLibrary = true
		err = ScanLibrary(comicDirs, st, coverDir, ss)
	}
	if err != nil {
		return err
	}
	there, err := st.SeriesExists(id)
	if err != nil {
		return err
	}
	after, err := comics()
	if err != nil {
		return err
	}
	out.Failed, out.Gone, out.StillCopying = false, !there, ss.Copying()
	if out.WholeLibrary { // a comic with a new name has a new id, and isn't new
		out.NewIssues = max(0, len(after)-len(before))
		out.RemovedIssues = max(0, len(before)-len(after))
		return nil
	}
	for c := range after {
		if !before[c] {
			out.NewIssues++
		}
	}
	return nil
}

// HandleRescanSeries serves POST /library/{id}/refresh. How it went is in
// series_scan of the scan status.
func (s *Server) HandleRescanSeries(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sr, err := s.Store.GetSeries(id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if s.away(sr.FolderPath) {
		writeJSONError(w, http.StatusServiceUnavailable, problemText(driveAway, sr.FolderPath))
		return
	}
	if s.RescanSeries == nil || s.Admin == nil || s.Admin.ScanState == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "scanning isn't set up")
		return
	}
	if !s.RescanSeries(id) {
		writeJSONError(w, http.StatusConflict, "scan already in progress")
		return
	}
	log.Printf("scanning %s", sr.FolderPath)
	w.WriteHeader(http.StatusAccepted)
}

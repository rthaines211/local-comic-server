package server

import (
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// The disk space LCS takes for pictures it can make again: saved covers with the
// small pictures of pages, and unpacked pages. Neither holds anything of the
// owner's.

// StorageReport is what GET /library/storage answers, in bytes.
type StorageReport struct {
	Covers  int64   `json:"covers"`   // covers and small pictures of pages
	Pages   int64   `json:"pages"`    // unpacked comics and drawn PDFs
	Reading int64   `json:"reading"`  // copies of the comics being read
	LimitGB float64 `json:"limit_gb"` // the most that pages may take
}

// The limits someone can choose. A large CBR takes half a gigabyte unpacked.
const (
	pagesLimitLeast = 0.5
	pagesLimitMost  = 1000
)

func (s *Server) storageReport() StorageReport {
	rep := StorageReport{Covers: treeSize(s.CoverDir), Pages: archive.PageCacheSize()}
	if s.Reading != nil {
		rep.Reading = treeSize(s.Reading.dir)
	}
	if s.Admin != nil && s.Admin.Config != nil {
		rep.LimitGB = s.Admin.Config.Snapshot().CBRCacheMaxGB
	}
	return rep
}

// treeSize is what the files in dir take together. One that goes meanwhile isn't
// counted.
func treeSize(dir string) (total int64) {
	if dir == "" {
		return 0
	}
	filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	return total
}

// HandleStorage serves GET /library/storage.
func (s *Server) HandleStorage(w http.ResponseWriter, r *http.Request) {
	writeStorage(w, s.storageReport())
}

func writeStorage(w http.ResponseWriter, rep StorageReport) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(rep)
}

// HandleSetStorage serves PUT /library/storage: the most that unpacked pages may
// take. What is over it goes at once, the longest unread first.
func (s *Server) HandleSetStorage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LimitGB float64 `json:"limit_gb"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if !(body.LimitGB >= pagesLimitLeast && body.LimitGB <= pagesLimitMost) {
		writeJSONError(w, http.StatusBadRequest, "limit_gb must be from 0.5 to 1000")
		return
	}
	if s.Admin == nil || s.Admin.Config == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "this server has no settings to save it in")
		return
	}
	if err := s.Admin.Config.SetCBRCacheMaxGB(body.LimitGB); err != nil {
		log.Printf("storage: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "the limit couldn't be saved")
		return
	}
	archive.SetCBRCacheMaxGB(body.LimitGB)
	archive.EvictCBRCache()
	writeStorage(w, s.storageReport())
}

// HandleClearStorage serves DELETE /library/storage. It leaves the pages of a
// comic that is open, and the covers of comics whose drive is away: those can't
// be made again now.
func (s *Server) HandleClearStorage(w http.ResponseWriter, r *http.Request) {
	before := s.storageReport()
	archive.ClearPageCache()
	if err := s.clearCovers(); err != nil {
		log.Printf("storage: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "the covers couldn't be cleared")
		return
	}
	if s.Covers != nil {
		s.Covers.Wake()
	}
	after := s.storageReport()
	log.Printf("storage: cleared %d MB", (before.Covers+before.Pages-after.Covers-after.Pages)>>20)
	writeStorage(w, after)
}

func (s *Server) clearCovers() error {
	if s.CoverDir == "" {
		return nil
	}
	keep, err := s.coversToKeep()
	if err != nil {
		return err
	}
	files, err := os.ReadDir(s.CoverDir)
	if err != nil {
		return err
	}
	for _, e := range files {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".jpg") || keep[store.FoldName(name)] ||
			!strings.HasPrefix(name, "comic_") && !strings.HasPrefix(name, "series_") {
			continue
		}
		if err := os.Remove(filepath.Join(s.CoverDir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	root := pageThumbsRoot(s.CoverDir)
	comics, _ := os.ReadDir(root) // none yet
	for _, e := range comics {
		if e.IsDir() && len(e.Name()) == len(pageThumbName("")) && !keep[e.Name()] {
			if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// driveCheckTime is how long a drive has to show one of its comics before its
// covers are kept; a var for tests.
var driveCheckTime = 5 * time.Second

// coversToKeep names the covers and page pictures of comics on a drive that is
// away or doesn't answer.
func (s *Server) coversToKeep() (map[string]bool, error) {
	all, err := s.Store.ListSeries()
	if err != nil {
		return nil, err
	}
	issues, err := s.Store.ListIssueFiles()
	if err != nil {
		return nil, err
	}
	// A few comics of each drive tell for all of it: some may just have been
	// deleted.
	const enough = 5
	samples := map[string][]string{}
	driveOfDir := map[string]string{}
	seriesDrive := map[string]string{} // of the comic its cover is from
	comicDrive := map[string]string{}
	for i := range all {
		sr := &all[i]
		first := pathToID(filepath.ToSlash(sr.CoverPath))
		for n, iss := range issues[sr.ID] {
			dir := store.IssueDir(sr.FolderPath, iss.ID, iss.Filename, iss.Root)
			drive, ok := driveOfDir[dir]
			if !ok {
				drive = s.driveOf(filepath.Join(dir, iss.Filename))
				driveOfDir[dir] = drive
			}
			comicDrive[iss.ID] = drive
			if n == 0 || iss.ID == first {
				seriesDrive[sr.ID] = drive
			}
			if len(samples[drive]) < enough {
				samples[drive] = append(samples[drive], filepath.Join(dir, iss.Filename))
			}
		}
	}
	away := map[string]bool{}
	for drive, paths := range samples {
		away[drive] = store.RootOffline(drive) || !anyThere(paths)
	}
	keep := map[string]bool{}
	for id, drive := range seriesDrive {
		if away[drive] {
			keep[store.FoldName(store.CoverFile("series", id))] = true
		}
	}
	for id, drive := range comicDrive {
		if away[drive] {
			keep[store.FoldName(store.CoverFile("comic", id))] = true
			keep[pageThumbName(id)] = true
		}
	}
	return keep, nil
}

func anyThere(paths []string) bool {
	found := make(chan bool, 1) // a drive that hangs holds only the goroutine
	go func() {
		for _, p := range paths {
			if _, err := os.Stat(p); err == nil {
				found <- true
				return
			}
		}
		found <- false
	}()
	select {
	case ok := <-found:
		return ok
	case <-time.After(driveCheckTime):
		return false
	}
}

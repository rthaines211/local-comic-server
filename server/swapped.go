package server

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// A comic can be swapped for a better copy under the same name. The next scan
// finds that, but someone may open it before. So whoever is asked for a comic
// compares its file with the one that was scanned.

// fileNow is where a comic is and the state of its file, or ok false when its
// drive doesn't say so right away: for an answer that can do without.
func (s *Server) fileNow(id string) (path string, now store.FileStamp, ok bool) {
	places := s.comicPlaces(id)
	for _, p := range places {
		if s.beingAsked(p) != nil {
			return "", now, false
		}
	}
	type result struct {
		path string
		now  store.FileStamp
	}
	ch := make(chan result, 1)
	go func() {
		path, err := s.resolveComicPath(id)
		if err != nil {
			ch <- result{}
			return
		}
		ch <- result{path, statStamp(path)}
	}()
	timer := time.NewTimer(driveQuickTime)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.path, r.now, r.now.Size > 0
	case <-timer.C:
		for _, p := range places {
			s.askDrive(p) // so that the others don't wait for it
		}
		return "", now, false
	}
}

// noticeSwap brings the library up to date about a comic whose file isn't the
// one that was scanned: its details, and its series' cover when that is from it.
// It does so in the background, as a scan would.
func (s *Server) noticeSwap(id, path string, now store.FileStamp) {
	if s.Store == nil || s.scanning() {
		return // the scan sees to it
	}
	was := s.Store.IssueStamp(id)
	if was.Size == 0 || was.MTime == 0 || now.Size == 0 || was == now {
		return
	}
	if _, busy := s.swaps.LoadOrStore(id, true); busy {
		return
	}
	go func() {
		defer s.swaps.Delete(id)
		if age := time.Since(time.UnixMilli(now.MTime)).Abs(); age < freshFor { // it may still be coming in
			time.Sleep(settleFor)
		}
		if statStamp(path) != now || !allThere(path) || s.scanning() {
			return // the next one who asks, or the next scan
		}
		if err := s.takeSwap(id, path, now); err != nil {
			log.Printf("swapped: %s: %v", path, err)
			return
		}
		log.Printf("swapped: %s is another file now", path)
		if s.Covers != nil {
			s.Covers.Wake()
		}
	}()
}

func (s *Server) takeSwap(id, path string, now store.FileStamp) error {
	seriesID, err := s.Store.SeriesIDForComic(id)
	if err != nil {
		return err
	}
	sr, err := s.Store.GetSeries(seriesID)
	if err != nil {
		return err
	}
	d, ok := readIssueDetails(sr.FolderPath, id, path)
	if !ok {
		return nil // its drive went away
	}
	if err := s.Store.SetIssueStamps(map[string]store.FileStamp{id: now}); err != nil {
		return err
	}
	if err := s.Store.SaveFileDetails(sr.ID, pathToID(filepath.ToSlash(sr.CoverPath)), map[string]store.FileDetails{id: d}); err != nil {
		return err
	}
	if d.Problem == "" || d.Problem == archive.Incomplete {
		notePages(s.Store, id, path, now, d.Problem == archive.Incomplete)
	}
	if d.Problem == "" {
		fitPlace(s.Store, id, path)
	}
	// The series' cover too, now and not when nobody reads any more.
	if sr.Cover == "" && s.Covers != nil && pathToID(filepath.ToSlash(sr.CoverPath)) == id {
		s.Covers.make(store.CoverFile("series", sr.ID), func() (coverPicture, error) { return coverOf(sr, []string{path}) })
	}
	return s.Store.TouchSeries(sr.ID) // devices keep covers until the series changes
}

// fitPlace is store.FitPlace for the file at path. Only a comic that someone is
// in the middle of is opened for it.
func fitPlace(st *store.Store, id, path string) {
	p, err := st.GetProgress(id)
	if err != nil || p == nil || p.CurrentPage <= 0 || p.CurrentPage >= p.TotalPages {
		return
	}
	names, err := archive.PageNames(path)
	if err == nil && len(names) > 0 {
		err = st.FitPlace(id, len(names))
	}
	if err != nil {
		log.Printf("reading place in %s: %v", path, err)
	}
}

func (s *Server) scanning() bool {
	return s.Admin != nil && s.Admin.ScanState != nil && s.Admin.ScanState.IsScanning()
}

// pagesHow is part of what a device knows a page by. Raise the number when the
// same file is shown in another way: its pages in another order, for example.
const pagesHow = "1"

// keepFor lets a device show a picture again without asking for a short while,
// and after that ask whether it is still the same, which costs next to nothing.
// is says what picture it is. It reports whether the device has it, and then
// that was the answer.
func keepFor(w http.ResponseWriter, r *http.Request, is ...string) (has bool) {
	sum := sha256.Sum256([]byte(strings.Join(is, "\n")))
	tag := `"` + hex.EncodeToString(sum[:12]) + `"`
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "public, max-age=300")
	}
	w.Header().Set("ETag", tag)
	for _, had := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		if strings.TrimPrefix(strings.TrimSpace(had), "W/") == tag {
			w.WriteHeader(http.StatusNotModified)
			return true
		}
	}
	return false
}

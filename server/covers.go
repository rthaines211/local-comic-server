package server

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/store"
)

// A shelf asks for all its covers at once. Only a few are made at a time, for
// each library folder on its own, so that a drive that hangs holds up its own
// covers only.
const coversAtOnce = 4

var coverSlots sync.Map // library folder -> chan struct{}

func coverSlot(absPath string) chan struct{} {
	root, _ := store.RootOf(absPath)
	slots, _ := coverSlots.LoadOrStore(root, make(chan struct{}, coversAtOnce))
	return slots.(chan struct{})
}

// serveSavedCover sends the cover saved as name, if there is one. stamp is of
// the file it should be from (see upToDate). One that is out of date is sent all
// the same, because the shelf is waiting and its comic can be away, and refresh
// is called to have it made again; the device asks again next time.
func (s *Server) serveSavedCover(w http.ResponseWriter, r *http.Request, name, stamp string, refresh func()) bool {
	if s.CoverDir == "" {
		return false
	}
	path := filepath.Join(s.CoverDir, name)
	note, ok := noteOf(path)
	if !ok {
		return false
	}
	if !upToDate(note, stamp) {
		w.Header().Set("Cache-Control", "no-cache")
		refresh()
	}
	if keepFor(w, r, name, note) {
		return true
	}
	http.ServeFile(w, r, path)
	return true
}

// coverOfAnother reports whether the cover saved as name was made from another
// file than the one with this stamp: the comic was swapped.
func (s *Server) coverOfAnother(name, stamp string) bool {
	if s.CoverDir == "" || stamp == "" {
		return false
	}
	note, _ := noteOf(filepath.Join(s.CoverDir, name))
	return upToDate(note, "") && !upToDate(note, stamp)
}

// serveNewCover makes a cover, saves it as name and sends it. path is where the
// comic is, and errors are about it; stamp is of its file, "" when not known.
func (s *Server) serveNewCover(w http.ResponseWriter, r *http.Request, name, path, stamp string, make func() (coverPicture, error)) {
	slot := coverSlot(path)
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-r.Context().Done():
		return
	}
	if !s.coverOfAnother(name, stamp) && s.serveSavedCover(w, r, name, "", func() {}) { // someone else asked for it too
		return
	}
	cover, err := make()
	if cover.data == nil && s.serveSavedCover(w, r, name, "unknown", func() {}) {
		return // the old one is better than none
	}
	if cover.data == nil && strings.HasPrefix(name, "series_") && fileIsBad(path, err) {
		// None of its comics can be read: there is no cover, and nothing failed.
		code := whyNot(path, err)
		if code == "" {
			code = archive.Empty
		}
		writeProblem(w, http.StatusNotFound, code, path)
		return
	}
	if cover.data == nil {
		s.writeNotOpened(w, path, err)
		return
	}
	if cover.made && s.CoverDir != "" {
		if err := saveWhole(filepath.Join(s.CoverDir, name), cover.data); err != nil {
			log.Printf("saving the cover of %s: %v", filepath.Base(path), err)
		}
	}
	w.Header().Set("Content-Type", cover.contentType)
	note, _ := splitNote(cover.data)
	if note == "" {
		note = stamp // a page as it is
	}
	if keepFor(w, r, name, note) {
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(cover.data)))
	w.Write(cover.data)
}

// comicCover makes a comic's cover and leaves the comic closed, unless someone
// is reading it.
func comicCover(path string) (coverPicture, error) {
	if incloud.Only(path) {
		return coverPicture{}, incloud.Err // a shelf of covers would download them all
	}
	stamp := comicStamp(path) // before it is read
	var src coverSource
	file := fileStamp(path)
	archiveMu.Lock()
	c := openedLocked(path, file)
	archiveMu.Unlock()
	if c != nil {
		defer c.release()
		c.mu.RLock()
		src = coverSourceOf(path, c.reader)
		c.mu.RUnlock()
		src.page = c.pageAt
	} else {
		ar, err := archive.OpenFront(path, coverPages+nextPages)
		if err != nil {
			return coverPicture{}, err
		}
		defer ar.Close()
		src = coverSourceOf(path, ar)
	}
	cover, err := makeCover(src)
	if cover.made {
		cover.data = withNote(cover.data, coverNote(stamp))
	}
	return cover, err
}

// How many comics of a series to try for its cover.
const coverComics = 10

// seriesCover makes a series' cover from its first comic, or from the next good
// one when that is damaged. Then it still has the stamp of the first, so that a
// good copy of that takes over. paths are its comics, the first one first.
func seriesCover(paths []string) (coverPicture, error) {
	var first coverPicture
	var firstErr error
	stamp := ""
	for i, path := range paths[:min(len(paths), coverComics)] {
		if i == 0 {
			stamp = comicStamp(path)
		}
		cover, err := comicCover(path)
		if cover.made {
			if i > 0 {
				if errors.Is(firstErr, incloud.Err) {
					stamp += forNow
				}
				_, picture := splitNote(cover.data)
				cover.data = withNote(picture, coverNote(stamp))
				log.Printf("cover of %s: from %s, because the first comic gives none: %v", filepath.Base(filepath.Dir(path)), filepath.Base(path), firstErr)
			}
			return cover, nil
		}
		if i == 0 {
			first, firstErr = cover, err
		}
		if !fileIsBad(path, err) {
			break // nothing is wrong with the comic: its drive is away, or we failed
		}
	}
	return first, firstErr
}

// forNow ends the stamp of a cover from another comic than the first, because that
// one is only in a cloud.
const forNow = " for now"

// fileIsBad reports whether a comic gave err because of its own file.
func fileIsBad(path string, err error) bool {
	if errors.Is(err, errNoCoverPage) || errors.Is(err, archive.ErrEmpty) {
		return true
	}
	switch whyNot(path, err) {
	case "", missing, driveAway, driveStuck, diskFull, archive.Slow:
		return false
	}
	return true
}

// comicPaths is where a series' comics are, first the one its cover is from.
func comicPaths(sr *store.Series, issues []store.IssueFile) []string {
	first := pathToID(filepath.ToSlash(sr.CoverPath))
	var paths []string
	for _, iss := range issues {
		path := filepath.Join(store.IssueDir(sr.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename)
		if iss.ID == first {
			paths = append([]string{path}, paths...)
		} else {
			paths = append(paths, path)
		}
	}
	return paths
}

// CoverKeeper makes saved covers again in the background when they are out of
// date: made by an older version, or from a file that has changed. It also makes
// what series lack. It gives way to scans and to people reading.
type CoverKeeper struct {
	s        *Server
	scanning func() bool
	wake     chan struct{}

	mu    sync.Mutex
	asked []string // comics whose cover someone is looking at
	sweep bool

	gaveUp map[string]string // series -> stamp of the comic that gives no cover
}

func StartCoverKeeper(s *Server, scanning func() bool) *CoverKeeper {
	k := &CoverKeeper{s: s, scanning: scanning, wake: make(chan struct{}, 1), gaveUp: map[string]string{}}
	if s.CoverDir == "" {
		return k
	}
	s.Covers = k
	k.Wake()
	go func() {
		for range k.wake {
			k.makeAsked()
			k.mu.Lock()
			sweep := k.sweep
			k.sweep = false
			k.mu.Unlock()
			if sweep {
				k.makeSeries()
			}
		}
	}()
	return k
}

// Wake has it look at every series. Call it after every scan.
func (k *CoverKeeper) Wake() {
	k.mu.Lock()
	k.sweep = true
	k.mu.Unlock()
	k.poke()
}

func (k *CoverKeeper) poke() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// ask has a comic's cover made soon. The ones asked for last matter most: they
// are on screen now.
func (k *CoverKeeper) ask(id string) {
	if k == nil {
		return
	}
	k.mu.Lock()
	k.asked = slices.DeleteFunc(k.asked, func(a string) bool { return a == id })
	k.asked = append(k.asked, id)
	if len(k.asked) > 500 {
		k.asked = k.asked[1:]
	}
	k.mu.Unlock()
	k.poke()
}

func (k *CoverKeeper) makeAsked() {
	for {
		k.mu.Lock()
		n := len(k.asked)
		if n == 0 {
			k.mu.Unlock()
			return
		}
		id := k.asked[n-1]
		k.asked = k.asked[:n-1]
		k.mu.Unlock()
		path, err := k.s.resolveComicPath(id)
		if err != nil {
			continue
		}
		note, _ := noteOf(k.file(store.CoverFile("comic", id)))
		if upToDate(note, comicStamp(path)) {
			continue
		}
		k.make(store.CoverFile("comic", id), func() (coverPicture, error) { return comicCover(path) })
	}
}

func (k *CoverKeeper) file(name string) string { return filepath.Join(k.s.CoverDir, name) }

// makeSeries goes over every series, in the order they last changed: a device
// that gets one again must not find them in another order.
func (k *CoverKeeper) makeSeries() {
	all, err := k.s.Store.ListSeries()
	if err != nil {
		log.Printf("covers: %v", err)
		return
	}
	issues, err := k.s.Store.ListIssueFiles()
	if err != nil {
		log.Printf("covers: %v", err)
		return
	}
	slices.SortStableFunc(all, func(a, b store.Series) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	byID := map[string]store.IssueFile{}
	for i := range all {
		if all[i].ChosenCover != "" { // rare
			for _, files := range issues {
				for _, f := range files {
					byID[f.ID] = f
				}
			}
			break
		}
	}
	made := 0
	defer func() {
		if made > 0 {
			log.Printf("covers: made %d again", made)
		}
	}()
	for i := range all {
		sr := &all[i]
		files := issues[sr.ID]
		stamp := ""
		if at := slices.IndexFunc(files, func(f store.IssueFile) bool { return f.ID == pathToID(filepath.ToSlash(sr.CoverPath)) }); at >= 0 {
			stamp = noteStamp(files[at].Size, files[at].MTime)
		}
		if sr.Cover != "" {
			stamp = sr.CoverStamp
		}
		chosen, isChosen := byID[sr.ChosenCover]
		if isChosen {
			stamp = chosenStamp(sr.ChosenCover, noteStamp(chosen.Size, chosen.MTime))
		}
		name := store.CoverFile("series", sr.ID)
		note, had := noteOf(k.file(name))
		if len(files) == 0 || upToDate(note, stamp) || stamp != "" && note == coverNote(stamp+forNow) && incloud.Only(comicPaths(sr, files)[0]) || stamp != "" && k.gaveUp[sr.ID] == stamp {
			continue
		}
		if !k.free() {
			return // the scan wakes us when it's done
		}
		paths := comicPaths(sr, files)
		if store.FolderOffline(paths[0]) {
			continue
		}
		pick := ""
		if isChosen {
			if pick, err = k.s.resolveComicPath(sr.ChosenCover); err != nil {
				continue // it is away; the cover from it stays
			}
		}
		delete(k.gaveUp, sr.ID)
		changed, err := k.make(name, func() (coverPicture, error) { return pickedCover(sr, pick, paths) })
		if err != nil && stamp != "" && fileIsBad(paths[0], err) && !errors.Is(err, incloud.Err) {
			k.gaveUp[sr.ID] = stamp
		}
		if changed {
			made++
		}
		if changed && had {
			// Devices keep a series' cover until the series changes.
			if err := k.s.Store.TouchSeries(sr.ID); err != nil {
				log.Printf("covers: %v", err)
			}
		}
	}
}

// free waits until nobody is reading and the quiet hours are over. It is false when a scan is on.
func (k *CoverKeeper) free() bool {
	for {
		k.makeAsked()
		if k.scanning() {
			return false
		}
		if !k.s.RecentlyActive() && !k.s.quiet() {
			time.Sleep(coverPause)
			return true
		}
		time.Sleep(time.Second)
	}
}

// coverPause leaves the disk to others between two covers; a var for tests.
var coverPause = 50 * time.Millisecond

// make saves a cover as name. changed says whether it looks any different.
func (k *CoverKeeper) make(name string, cover func() (coverPicture, error)) (changed bool, err error) {
	defer caught("covers: "+name, func() { changed, err = false, errNoCoverPage })
	c, err := cover()
	if !c.made {
		log.Printf("covers: %s: %v", name, err)
		return false, err
	}
	old, _ := os.ReadFile(k.file(name))
	_, was := splitNote(old)
	_, is := splitNote(c.data)
	if err := saveWhole(k.file(name), c.data); err != nil {
		log.Printf("covers: %s: %v", name, err)
		return false, err
	}
	return !bytes.Equal(was, is), nil
}

// cleanCovers removes the covers and page pictures of what isn't in the library.
// They are made again for a comic that comes back. Call it when a scan has
// ended: during one, a new series' cover is there before the series.
func cleanCovers(st *store.Store, coverDir string) (removed int, err error) {
	if coverDir == "" {
		return 0, nil
	}
	start := time.Now()
	series, err := st.ListSeriesIDs()
	if err != nil {
		return 0, err
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return 0, err
	}
	keep := map[string]bool{}
	for _, id := range series {
		keep[store.FoldName(store.CoverFile("series", id))] = true // a disk can store its accents another way
	}
	for _, files := range issues {
		for _, f := range files {
			keep[store.CoverFile("comic", f.ID)] = true
			keep[pageThumbName(f.ID)] = true
		}
	}
	// Only what this server made and nobody made just now.
	old := func(e os.DirEntry, age time.Duration) bool {
		fi, err := e.Info()
		return err == nil && fi.ModTime().Before(start.Add(-age))
	}
	files, err := os.ReadDir(coverDir)
	if err != nil {
		return 0, err
	}
	for _, e := range files {
		name := e.Name()
		if e.IsDir() {
			continue
		}
		gone := strings.HasSuffix(name, ".jpg") &&
			(strings.HasPrefix(name, "comic_") && !keep[name] || strings.HasPrefix(name, "series_") && !keep[store.FoldName(name)])
		half, _ := filepath.Match(savingPattern, name) // left by a crash
		if gone && old(e, 0) || half && old(e, time.Hour) {
			if os.Remove(filepath.Join(coverDir, name)) == nil {
				removed++
			}
		}
	}
	root := pageThumbsRoot(coverDir)
	comics, _ := os.ReadDir(root) // none yet
	for _, e := range comics {
		if e.IsDir() && len(e.Name()) == len(pageThumbName("")) && !keep[e.Name()] && old(e, 0) {
			if os.RemoveAll(filepath.Join(root, e.Name())) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

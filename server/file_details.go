package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// scanDetailsTime is how long a scan keeps reading titles, summaries and dates
// from the files before it counts as finished. That is enough for a library of
// normal size to be complete right after its first scan; the rest of a big one
// is read afterwards, with the library already in use (DetailsReader).
var scanDetailsTime = 15 * time.Second

// ReadFileDetails reads what comics say about themselves, for each one that
// wasn't read yet or has changed, until stop says so. It changes no file.
func ReadFileDetails(st *store.Store, stop func() bool) error {
	return readDetails(st, 0, stop) // one at a time: someone may be reading a comic
}

// readDetails is ReadFileDetails with atOnce comics read side by side.
func readDetails(st *store.Store, atOnce int, stop func() bool) error {
	unread, err := st.ListUnreadFiles()
	if err != nil {
		return err
	}
	return readThese(st, unread, atOnce, stop)
}

func readThese(st *store.Store, unread []store.UnreadSeries, atOnce int, stop func() bool) error {
	type comic struct{ folder, id, root, path string }
	var comics []comic
	for _, sr := range unread {
		home, _ := store.RootOf(sr.Folder)
		for _, iss := range sr.Issues {
			root := home
			if iss.Root != "" {
				root = iss.Root
			}
			comics = append(comics, comic{sr.Folder, iss.ID, root,
				filepath.Join(store.IssueDir(sr.Folder, iss.ID, iss.Filename, iss.Root), iss.Filename)})
		}
	}
	failures := map[string]int{} // library folder -> comics in a row its drive didn't give us
	away := func(root string) bool {
		return failures[root] >= maxConsecutiveScanFailures || store.RootOffline(root)
	}
	type result struct {
		store.FileDetails
		stamp store.FileStamp // of the file just before it was read
		ok    bool
	}
	look := func(folder, id, path string) (r result) {
		r.stamp = statStamp(path)
		r.FileDetails, r.ok = readIssueDetails(folder, id, path)
		return r
	}
	ahead := newReadAhead(len(comics), atOnce, func(i int) func() result {
		c := comics[i]
		if away(c.root) {
			return nil
		}
		return func() result {
			defer takeTurn(c.path)()
			return look(c.folder, c.id, c.path)
		}
	})
	begin := 0
	var alone pace // for what isn't read ahead
	for _, sr := range unread {
		details := map[string]store.FileDetails{}
		var pages []func()
		for i, iss := range sr.Issues {
			turn := begin + i
			root, path := comics[turn].root, comics[turn].path
			if stop() {
				break
			}
			if away(root) {
				continue
			}
			r, read := ahead.take(turn)
			if !read || r.ok && r.Problem == archive.Slow { // it may have waited for the others
				alone.next()
				r = look(sr.Folder, iss.ID, path)
			}
			d := r.FileDetails
			if !r.ok {
				failures[root]++
				continue // asked again after the next scan
			}
			failures[root] = 0
			if d.Problem == "" || d.Problem == archive.Incomplete {
				was, _, err := st.FileRead(iss.ID)
				// Only another date is the same comic copied to another disk.
				swapped := err == nil && was.Size > 0 && was.Size != r.stamp.Size
				pages = append(pages, func() {
					notePages(st, iss.ID, path, r.stamp, d.Problem == archive.Incomplete)
					if swapped && d.Problem == "" {
						fitPlace(st, iss.ID, path)
					}
				})
			}
			if d.Problem == whyInCloud {
				if readBefore(st, iss.ID) {
					continue // what it said when it was here still holds
				}
				details[iss.ID] = d
				continue
			}
			details[iss.ID] = d // only its Problem, for a damaged comic, until it changes
			if d.Problem != "" {
				log.Printf("details: %s: %s", path, problemText(d.Problem, path))
			}
			if scanFileDelay > 0 {
				time.Sleep(scanFileDelay)
			}
		}
		begin += len(sr.Issues)
		if len(details) > 0 {
			if err := st.SaveFileDetails(sr.ID, sr.First, details); err != nil {
				return err
			}
		}
		for _, note := range pages { // now that each comic has a row
			note()
		}
		if stop() {
			return nil
		}
	}
	return nil
}

// notePages is told about each comic whose file was opened: stamp is the file,
// and incomplete whether it was cut off. When it was at an earlier look, the
// reading place, bookmarks and chapters move to where the same pages are now.
func notePages(st *store.Store, id, path string, stamp store.FileStamp, incomplete bool) {
	was, err := st.PartialPages(id)
	if err == nil && (len(was.Names) == 0 && !incomplete || was.FileStamp == stamp) {
		return
	}
	now := store.PartialPages{FileStamp: stamp}
	if err == nil {
		now.Names, err = archive.PageNames(path)
	}
	// Fewer pages than before is a new copy that is still coming in.
	if err == nil && len(now.Names) > 0 && (!incomplete || len(now.Names) >= len(was.Names)) {
		err = st.SetPartialPages(id, was, now, incomplete)
	}
	if err != nil {
		log.Printf("pages of %s: %v", path, err)
	}
}

// statStamp is the state of a comic's file, as a scan notes it.
func statStamp(path string) (f store.FileStamp) {
	if fi, err := os.Stat(path); err == nil {
		f.Size, f.MTime = fi.Size(), fi.ModTime().UnixMilli()
	}
	return f
}

// quietLook is how often work that waits for the quiet hours to end looks; a var
// for tests.
var quietLook = 5 * time.Second

// DetailsReader reads in the background what scans leave, and at the start what
// a library scanned by an older version lacks. It gives way to a scan.
type DetailsReader struct {
	st       *store.Store
	scanning func() bool
	quiet    func() bool // the drives are to be left alone; never nil
	done     func()
	wake     chan struct{}
	mu       sync.Mutex // keeps a wake from getting lost between a pass and busy
	busy     bool
}

// StartDetailsReader starts one. done, which may be nil, is called each time it
// has been through the library. While quiet, which may be nil too, it waits.
func StartDetailsReader(st *store.Store, scanning, quiet func() bool, done func()) *DetailsReader {
	if quiet == nil {
		quiet = func() bool { return false }
	}
	r := &DetailsReader{st: st, scanning: scanning, quiet: quiet, done: done, wake: make(chan struct{}, 1)}
	r.Wake()
	go func() {
		for range r.wake {
			for {
				for r.quiet() {
					time.Sleep(quietLook)
				}
				if err := ReadFileDetails(r.st, func() bool { return r.scanning() || r.quiet() }); err != nil {
					log.Printf("details: %v", err)
				}
				if !r.quiet() {
					break // else they began meanwhile, and cut it short
				}
			}
			if n, err := r.st.RebuildFileArcs(); err != nil {
				log.Printf("story arcs in the comics' details: %v", err)
			} else if n > 0 {
				log.Printf("story arcs in the comics' details: %d changed", n)
			}
			r.mu.Lock()
			r.busy = len(r.wake) > 0
			again := r.busy
			r.mu.Unlock()
			if again {
				continue
			}
			if r.done != nil {
				r.done()
			}
		}
	}()
	return r
}

// Wake has it look for unread comics. Call it after every scan.
func (r *DetailsReader) Wake() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy = true
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Busy is whether it's reading, or about to.
func (r *DetailsReader) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.busy
}

// readIssueDetails is readFileDetails for a comic of the series in folder. As in
// the scan, the number of a comic among a series' specials doesn't count.
func readIssueDetails(folder, id, path string) (store.FileDetails, bool) {
	d, ok := readFileDetails(path)
	name := filepath.Base(path)
	// "" for the root: where it would be if it weren't in another library folder.
	if inSpecials(folder, store.IssueDir(folder, id, name, "")) {
		d.Number = ""
	}
	return d, ok
}

// readFileDetails reads a comic's ComicInfo.xml, and notes in Problem why the
// comic can't be read. ok is false when its drive didn't give us the file.
func readFileDetails(path string) (d store.FileDetails, ok bool) {
	if incloud.Only(path) {
		return store.FileDetails{Problem: whyInCloud}, true
	}
	type result struct {
		d  store.FileDetails
		ok bool
	}
	if archive.IsPDF(path) {
		archive.PreparePDF() // slow once; not this file's fault, so not on its clock
	}
	ch := make(chan result, 1)
	go func() {
		defer caught("details: "+path, func() { ch <- result{store.FileDetails{Problem: archive.Damaged}, true} })
		data, pages, err := archive.InspectPages(path)
		problem := ""
		if err != nil {
			if problem = whyNot(path, err); problem == missing || problem == driveAway || problem == driveStuck {
				ch <- result{}
				return
			}
			if problem == "" {
				log.Printf("details: %s: %v", path, err)
			}
		}
		info, err := metadata.ParseComicInfo(data)
		if err != nil {
			log.Printf("details: %s: %v", path, err)
			info = &metadata.ComicInfo{}
		}
		d := fileDetails(info)
		d.Problem, d.Pages = problem, pages
		ch <- result{d, true}
	}()
	timeout := scanTimeoutFor(path)
	select {
	case r := <-ch:
		return r.d, r.ok
	case <-time.After(timeout):
		log.Printf("details: timeout reading %s (>%s), skipping", path, timeout)
		return store.FileDetails{Problem: archive.Slow}, fileReads(path)
	}
}

func fileDetails(info *metadata.ComicInfo) store.FileDetails {
	d := store.FileDetails{
		VineIssue: info.VineIssue, VineVolume: info.VineVolume, Series: strings.TrimSpace(info.Series),
		Title: strings.TrimSpace(info.Title), Summary: strings.TrimSpace(info.Summary), Number: parse.TagNumber(info.Number),
		Writer: info.Writer, Penciller: info.Penciller, Publisher: metadata.CanonicalPublisher(info.Publisher),
		Genres: collectGenres([]string{info.Genre}), Year: info.Year,
		Characters: store.Names(info.Characters), Teams: store.Names(info.Teams),
	}
	for _, a := range info.Arcs {
		d.Arcs = append(d.Arcs, store.FileArc{Name: a.Name, Number: a.Number})
	}
	if info.Year < 1800 || info.Year > 2200 {
		return d
	}
	d.Date = strconv.Itoa(info.Year)
	if info.Month >= 1 && info.Month <= 12 {
		d.Date = fmt.Sprintf("%s-%02d", d.Date, info.Month)
		// The 31st of June would turn into July 1.
		if day := time.Date(info.Year, time.Month(info.Month), info.Day, 0, 0, 0, 0, time.UTC); info.Day >= 1 && day.Day() == info.Day {
			d.Date = fmt.Sprintf("%s-%02d", d.Date, info.Day)
		}
	}
	return d
}

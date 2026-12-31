package server

import (
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// A scan can come by while comics are being copied or downloaded into the
// library. Half a file has no cover or looks damaged, so it waits for the next
// scan.
var (
	// freshFor is how long after its last change a file may still be growing.
	freshFor = 2 * time.Minute
	// settleFor is how long a scan watches such files.
	settleFor = 3 * time.Second
)

// SetSettling sets how long a file may still be growing after its last change,
// and how long a scan watches it. No time at all takes every file as it is.
func SetSettling(fresh, watch time.Duration) { freshFor, settleFor = fresh, watch }

// waitForCopies finds the comics that are still being written. A new one is
// taken out of entries; one that is in the library counts as the file it was, so
// that nothing about it changes yet. It returns how many there are.
func waitForCopies(st *store.Store, entries []seriesEntry, sizes fileSizes, times map[string]int64) ([]seriesEntry, int, error) {
	type file struct {
		path string
		now  store.FileStamp
	}
	stampOf := func(path string) store.FileStamp {
		key := comicKey(path)
		return store.FileStamp{Size: sizes[key], MTime: times[key]}
	}
	var fresh []file
	now := time.Now()
	for _, e := range entries {
		for _, c := range e.comics {
			path := filepath.Join(e.comicsDir(), c)
			f := file{path, stampOf(path)}
			// Either way: the clock of a network share can be ahead.
			if age := now.Sub(time.UnixMilli(f.now.MTime)).Abs(); f.now.MTime > 0 && age < freshFor {
				fresh = append(fresh, f)
			}
		}
	}
	if len(fresh) == 0 {
		return entries, 0, nil
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return nil, 0, err
	}
	series, err := st.ListSeries()
	if err != nil {
		return nil, 0, err
	}
	was := map[string]store.FileStamp{}      // by comicKey
	seenBefore := map[store.FileStamp]bool{} // also under another name
	for _, s := range series {
		for _, iss := range issues[s.ID] {
			f := store.FileStamp{Size: iss.Size, MTime: iss.MTime}
			was[comicKey(filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename))] = f
			seenBefore[f] = true
		}
	}
	fresh = slices.DeleteFunc(fresh, func(f file) bool { return seenBefore[f.now] })
	if len(fresh) == 0 {
		return entries, 0, nil
	}

	time.Sleep(settleFor)
	arriving := map[string]bool{} // by comicKey
	for _, f := range fresh {
		if statStamp(f.path) != f.now || !allThere(f.path) {
			arriving[comicKey(f.path)] = true
			log.Printf("scanner: %s is still being copied, left for the next scan", f.path)
		}
	}
	if len(arriving) == 0 {
		return entries, 0, nil
	}
	out := entries[:0:0]
	for _, e := range entries {
		e.comics = slices.DeleteFunc(slices.Clone(e.comics), func(c string) bool {
			key := comicKey(filepath.Join(e.comicsDir(), c))
			if !arriving[key] {
				return false
			}
			old, known := was[key]
			if known {
				sizes[key], times[key] = old.Size, old.MTime
			} else {
				delete(sizes, key)
				delete(times, key)
			}
			return !known
		})
		if len(e.comics) > 0 {
			out = append(out, e)
		}
	}
	return out, len(arriving), nil
}

// allThere reports whether a file that isn't growing looks like a whole comic.
// A download can pause for longer than a scan watches it, and some programs set
// the size first and fill the file later.
func allThere(path string) bool {
	defer takeTurn(path)()
	d, ok := readFileDetails(path)
	if !ok {
		return true // its drive didn't give it: the scan deals with that
	}
	switch d.Problem {
	case archive.Damaged, archive.Incomplete, archive.Empty, archive.Unsupported:
		return false
	}
	return true
}

func stillCopying(n int) string {
	if n == 1 {
		return "1 comic is still being copied, looking again soon"
	}
	return fmt.Sprintf("%d comics are still being copied, looking again soon", n)
}

// FollowUp scans again soon after a scan that left comics that were still being
// copied: the next one by the clock can be a day away, or never.
type FollowUp struct {
	scan  func()
	first time.Duration

	mu    sync.Mutex
	wait  time.Duration // before the last one
	timer *time.Timer
}

func NewFollowUp(scan func()) *FollowUp { return &FollowUp{scan: scan, first: time.Minute} }

// After is told by every scan how many comics it left. A long copy is looked at
// less and less often, up to every 16 minutes.
func (f *FollowUp) After(left int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.timer != nil {
		f.timer.Stop()
	}
	if left == 0 {
		f.wait = 0
		return
	}
	f.wait = min(max(f.wait*2, f.first), 16*f.first)
	f.timer = time.AfterFunc(f.wait, f.scan)
}

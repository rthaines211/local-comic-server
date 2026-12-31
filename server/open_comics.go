package server

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
)

// A comic someone reads stays open, so that its next page comes fast. An open
// file keeps its drive from being ejected, though, and costs a network share
// something, so it is let go soon after the last page and only a few are kept.
// Opening it again takes a moment.
const openComics = 8

// openComicFor is how long a comic nobody asks for stays open; a var for tests.
var openComicFor = 2 * time.Minute

// cachedArchive is an open comic. Whoever gets one calls release when done with
// it and with every page read from it.
type cachedArchive struct {
	path   string
	stamp  string         // fileStamp when it was opened
	reader archive.Reader // replaced under mu when a page can't be read
	mu     sync.Mutex     // per-archive lock for page reads

	// Under archiveMu.
	users   int
	dropped bool        // not kept: its last user closes it
	used    time.Time   // when its last user was done
	timer   *time.Timer // lets go of it
}

var (
	archiveMu    sync.Mutex
	archiveCache = make(map[string]*cachedArchive)
)

// pageAt reads a page. When that fails the comic is opened again and the page
// tried once more: an open file stays broken after its drive went away and came
// back, and a CBR's unpacked pages can be cleared from the cache. A PDF's reader
// opens the file for every page, so it needs neither that nor the lock, and a
// page it has already drawn shouldn't wait for one it is drawing.
func (c *cachedArchive) pageAt(i int) (io.ReadCloser, string, error) {
	if archive.IsPDF(c.path) {
		return c.reader.PageAt(i)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rc, contentType, err := c.reader.PageAt(i)
	if err == nil || i < 0 || i >= c.reader.PageCount() {
		return rc, contentType, err
	}
	fresh, openErr := archive.Open(c.path)
	if openErr != nil {
		return nil, "", err // still away; the next page tries again
	}
	c.reader.Close()
	c.reader = fresh
	return c.reader.PageAt(i)
}

// fileStamp tells one file from another that took its name, or "" when it can't
// be asked.
func fileStamp(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

// getArchive opens a comic, or returns it when it is open, and keeps it open
// for the next page.
func getArchive(absPath string) (*cachedArchive, error) { return openComic(absPath, true) }

// openComic is getArchive when keep is true. Without it, a comic that isn't
// open yet is closed on release: for a look into one comic after another.
func openComic(absPath string, keep bool) (*cachedArchive, error) {
	stamp := fileStamp(absPath)
	archiveMu.Lock()
	c := openedLocked(absPath, stamp)
	archiveMu.Unlock()
	if c != nil {
		return c, nil
	}

	ar, err := archive.Open(absPath) // slow, so not under the lock
	if err != nil {
		return nil, err
	}
	c = &cachedArchive{path: absPath, stamp: stamp, reader: ar, users: 1, dropped: !keep}
	if !keep {
		return c, nil
	}
	archiveMu.Lock()
	defer archiveMu.Unlock()
	if first := openedLocked(absPath, stamp); first != nil { // someone else was faster
		go ar.Close()
		return first, nil
	}
	archiveCache[absPath] = c
	trimLocked()
	return c, nil
}

// openedLocked returns the comic if it is open, for one more user. One that is
// another file by now is let go: a comic took its name, or its details were
// written.
func openedLocked(absPath, stamp string) *cachedArchive {
	c, ok := archiveCache[absPath]
	if !ok {
		return nil
	}
	if stamp != "" && c.stamp != stamp {
		c.dropLocked()
		return nil
	}
	c.users++
	if c.timer != nil {
		c.timer.Stop()
	}
	return c
}

func (c *cachedArchive) release() {
	archiveMu.Lock()
	defer archiveMu.Unlock()
	c.users--
	if c.users > 0 {
		return
	}
	if c.dropped {
		go c.reader.Close() // can hang on a drive that is gone
		return
	}
	c.used = time.Now()
	limit := openComicFor
	c.timer = time.AfterFunc(limit, func() {
		archiveMu.Lock()
		defer archiveMu.Unlock()
		if c.users == 0 && !c.dropped && time.Since(c.used) >= limit {
			c.dropLocked()
		}
	})
	trimLocked()
}

// dropLocked stops keeping a comic, and closes it unless it is in use.
func (c *cachedArchive) dropLocked() {
	delete(archiveCache, c.path)
	c.dropped = true
	if c.timer != nil {
		c.timer.Stop()
	}
	if c.users == 0 {
		go c.reader.Close()
	}
}

// trimLocked lets go of the comics that were read longest ago until openComics
// are left. One in use stays.
func trimLocked() {
	for len(archiveCache) > openComics {
		var oldest *cachedArchive
		for _, c := range archiveCache {
			if c.users == 0 && (oldest == nil || c.used.Before(oldest.used)) {
				oldest = c
			}
		}
		if oldest == nil {
			return
		}
		oldest.dropLocked()
	}
}

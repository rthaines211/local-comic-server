package server

import (
	"fmt"
	"image"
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
	mu     sync.RWMutex   // held for reading while the reader is used
	ahead  pagesAhead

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
// opens the file for every page, so it needs neither that nor the lock.
//
// Pages are read side by side: a device asks for several at once. No reader
// changes anything after it opened, and what PageAt returns doesn't need it any
// more, so only opening again has to have the comic to itself.
func (c *cachedArchive) pageAt(i int) (io.ReadCloser, string, error) {
	if archive.IsPDF(c.path) {
		return c.reader.PageAt(i)
	}
	c.mu.RLock()
	broken := c.reader
	rc, contentType, err := broken.PageAt(i)
	there := i >= 0 && i < broken.PageCount()
	c.mu.RUnlock()
	if err == nil || !there {
		return rc, contentType, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reader == broken { // else another page has opened it again
		fresh, openErr := archive.Open(c.path)
		if openErr != nil {
			return nil, "", err // still away; the next page tries again
		}
		c.reader.Close()
		c.reader = fresh
	}
	return c.reader.PageAt(i)
}

// pageSize is a page's width and height in pixels, 0 when its picture can't be
// understood. ok is false when the page can't be read.
func (c *cachedArchive) pageSize(i int) (w, h int, ok bool) {
	c.mu.RLock()
	switch r := c.reader.(type) {
	case interface{ PageSize(int) (w, h int) }: // a PDF: every page would have to be drawn
		w, h = r.PageSize(i)
		c.mu.RUnlock()
		return w, h, true
	case interface {
		OpenPage(int) (io.ReadCloser, error)
	}: // the start of the page says it, and spares the drive the rest
		if rc, err := r.OpenPage(i); err == nil {
			cfg, _, err := image.DecodeConfig(rc)
			rc.Close()
			if err == nil {
				c.mu.RUnlock()
				return cfg.Width, cfg.Height, true
			}
		}
	}
	c.mu.RUnlock()
	rc, _, err := c.pageAt(i)
	if err != nil {
		return 0, 0, false
	}
	defer rc.Close()
	cfg, _, err := image.DecodeConfig(rc)
	if err != nil {
		return 0, 0, true
	}
	return cfg.Width, cfg.Height, true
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

// ocrTextKey is the cache's key for the text read on a comic's pages.
func ocrTextKey(id, path string) string { return "ocrtext:" + id + ":" + fileStamp(path) }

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

	if keep {
		if err := bringHere(absPath); err != nil {
			return nil, err
		}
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
	c.ahead.close()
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

package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"syscall"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// Why a comic won't open, besides what can be wrong with the file itself
// (archive.Problem). The codes are part of the API: a device picks its own
// words by them, or shows ours. See docs/CONFIG.md, "When a comic won't open".
const (
	driveAway   = "drive_away"
	driveStuck  = "drive_stuck"
	missing     = "missing"
	noAccess    = "no_access"
	diskFull    = "disk_full"
	damagedPage = "damaged_page"
	largePage   = "too_large_page"

	// Only in the list of comics, from reading every page (page_check.go).
	damagedPages = "damaged_pages"
	driveError   = "drive_error"
)

var problemTexts = map[string]string{
	archive.Damaged:     "This comic's file is damaged. Replace it with a good copy.",
	archive.Incomplete:  "This comic's file is incomplete, so pages are missing. Replace it with a complete copy.",
	archive.Locked:      "This comic is locked with a password, so it can't be opened.",
	archive.Empty:       "There are no pages in this comic's file.",
	archive.TooLarge:    "This comic is too large to open.",
	archive.Unsupported: "This comic is packed in a way that can't be read here, or it needs a password. A CBZ of it would open.",
	archive.Slow:        "This comic took too long to open. Try again in a while.",
	driveAway:           "The drive this comic is on isn't connected to the computer that sends it.",
	driveStuck:          "The drive this comic is on isn't responding. Check that it's awake and connected, or try again in a moment.",
	missing:             "This comic's file isn't there any more. It was moved, renamed or deleted.",
	noAccess:            "The server isn't allowed to read this comic's file.",
	diskFull:            "The computer that sends this comic has no disk space left to open it.",
	damagedPage:         "This page is damaged.",
	largePage:           "This page is too large to show.",
	damagedPages:        "Some pages are damaged. Replace this comic with a good copy.",
	driveError:          "The drive couldn't read all of this comic's file. Replace the comic with a good copy, and check the drive if this happens with more of them.",
}

func problemText(code, path string) string {
	if code == whyInCloud {
		return inCloudText(path)
	}
	if code == archive.Locked && archive.IsEPUB(path) {
		return "The store this book came from copy-locked it, so it can't be opened here."
	}
	return problemTexts[code]
}

// writeProblem is writeJSONError with a code beside the text.
func writeProblem(w http.ResponseWriter, status int, code, path string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": problemText(code, path), "code": code})
}

// whyNot says why the comic at path gave err, or "" when it's the server that
// failed.
func whyNot(path string, err error) string {
	switch {
	case errors.Is(err, syscall.ENOSPC):
		return diskFull
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		return ""
	}
	if incloud.Only(path) || errors.Is(err, incloud.Err) {
		return whyInCloud
	}
	reads, late := driveGives(path)
	if late || errors.Is(err, errDriveStuck) {
		return driveStuck // slow, or about to go: nothing says that it's gone
	}
	if !reads {
		if _, serr := os.Stat(path); errors.Is(serr, fs.ErrNotExist) {
			return missing // the caller knows about drives
		}
		return driveAway
	}
	if f, oerr := os.Open(path); errors.Is(oerr, fs.ErrPermission) {
		return noAccess
	} else if oerr == nil {
		f.Close()
	}
	return archive.Problem(path, err)
}

// WhyNotOpened says in words why the comic at path gave err.
func WhyNotOpened(path string, err error) string {
	code := whyNot(path, err)
	if code == "" {
		return "LCS couldn't open this comic. Try again."
	}
	return problemText(code, path)
}

// away reports whether the drive or share that dir is on is gone.
func (s *Server) away(dir string) bool {
	root, ok := store.RootOf(dir)
	if !ok {
		return false
	}
	if store.RootOffline(root) || emptyRoot(root) { // also when it can't be read
		return true
	}
	mounts, err := s.Store.InnerMounts()
	if err != nil {
		return false
	}
	for _, m := range mounts {
		if inside(dir, m) && !mounted(m) {
			if here, err := holdsComics(s.Store, root, m); err == nil && !here {
				return true
			}
		}
	}
	return false
}

// writeNotFound answers for a comic that resolveComicPath didn't find.
func (s *Server) writeNotFound(w http.ResponseWriter, id string, err error) {
	if errors.Is(err, errDriveStuck) {
		writeStuck(w)
		return
	}
	if s.Store != nil {
		if dir, _, derr := s.Store.ComicDir(id); derr == nil {
			code := missing
			if s.away(dir) {
				code = driveAway
			}
			writeProblem(w, http.StatusNotFound, code, "")
			return
		}
	}
	writeJSONError(w, http.StatusNotFound, err.Error())
}

// writeNotOpened answers for a comic that was found and gave err. The status is
// what it was before there were codes, for the devices that go by that.
func (s *Server) writeNotOpened(w http.ResponseWriter, path string, err error) {
	code := whyNot(path, err)
	if code == missing && s.away(filepath.Dir(path)) {
		code = driveAway
	}
	if code == "" {
		writeInternalError(w, err)
		return
	}
	log.Printf("can't open %s: %s: %v", path, code, err)
	if code == driveStuck {
		writeStuck(w)
		return
	}
	writeProblem(w, http.StatusInternalServerError, code, path)
}

// writeNoPage answers for page number num, which gave err.
func (s *Server) writeNoPage(w http.ResponseWriter, c *cachedArchive, num int, err error) {
	c.mu.RLock()
	count := c.reader.PageCount()
	c.mu.RUnlock()
	code := ""
	switch {
	case num < 0 || num >= count && count > 0: // there is no such page
	case count == 0:
		code = noPages(c.path)
	default:
		code = whyNot(c.path, err)
		if code == missing && s.away(filepath.Dir(c.path)) {
			code = driveAway
		}
		if code == archive.Damaged {
			code = damagedPage // the comic did open
		}
		if code == archive.TooLarge {
			code = largePage
		}
	}
	if code == "" {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	log.Printf("page %d of %s: %s: %v", num, c.path, code, err)
	if code == driveStuck {
		writeStuck(w)
		return
	}
	writeProblem(w, http.StatusNotFound, code, c.path)
}

// noPages says why a comic that opened has no pages: it is empty, or so damaged
// or locked that none was found.
func noPages(path string) string {
	_, err := archive.Inspect(path)
	if code := archive.Problem(path, err); code != "" {
		return code
	}
	return archive.Empty
}

// unreadableComics lists the comics that can't be read, first the ones in the
// library and then the ePUBs locked by their store, and counts them. Comics
// whose folder is offline are left out: they can't be replaced now.
func (s *Server) unreadableComics(lockedEPUBs []string) (list []admin.UnreadableComic, count int) {
	list = []admin.UnreadableComic{}
	add := func(c admin.UnreadableComic) {
		if count++; count <= admin.MaxUnreadable {
			if c.Text == "" {
				c.Text = problemText(c.Code, c.Path)
			}
			list = append(list, c)
		}
	}
	if s.Store != nil {
		comics, err := s.Store.ListUnreadableComics()
		if err != nil {
			log.Printf("listing unreadable comics: %v", err)
		}
		checked, err := s.Store.ListBadComics()
		if err != nil {
			log.Printf("listing comics with damaged pages: %v", err)
		}
		// One that is in both lists is told once, with its pages.
		pages := map[string]store.CheckedComic{}
		for _, c := range checked {
			pages[c.ID] = c
		}
		for _, c := range comics {
			if !store.FolderOffline(c.Path) {
				add(withPages(c, pages[c.ID]))
			}
			delete(pages, c.ID)
		}
		for _, c := range checked {
			if _, left := pages[c.ID]; left && !store.FolderOffline(c.Path) {
				add(withPages(c.UnreadableComic, c))
			}
		}
	}
	for _, path := range lockedEPUBs {
		add(admin.UnreadableComic{Path: path, Code: archive.Locked})
	}
	return list, count
}

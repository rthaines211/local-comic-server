package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rthaines211/gutter-server/archive"
)

// A comic on a network drive or a USB disk is copied here while it is read, so
// that the story goes on when the drive drops. The copy is of the whole file, is
// never changed, and is thrown away some time after the last page. It outlives a
// restart: LCS starts its server again when a drive goes away.

const (
	readingCopyStays = 2 * time.Hour // after its last page
	readingCopyLook  = 10 * time.Minute
	readingCopyLeave = 5 << 30 // disk space a copy must leave free
	readingCopyChunk = 1 << 20
)

// freeSpace is how much room is left where dir is; a var for tests.
var freeSpace = func(dir string) (int64, bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, false
	}
	return int64(uint64(stat.Bavail) * uint64(stat.Bsize)), true
}

// readingCopy is what is known of one copy, and its note on disk.
type readingCopy struct {
	ID    string `json:"id"`
	From  string `json:"from"`
	File  string `json:"file"`  // its name in the folder
	Stamp string `json:"stamp"` // fileStamp of From, and of the copy
	Size  int64  `json:"size"`
	// Unpacked says that the pages are read from the page cache anyway, so the
	// copy is only for when From is away: it would be unpacked once more.
	Unpacked bool `json:"unpacked,omitempty"`

	whole bool // else it is being made, or not to be made
	used  time.Time
}

// ReadingCopies keeps the copies of the comics being read.
type ReadingCopies struct {
	dir string
	max int64

	mu     sync.Mutex
	copies map[string]*readingCopy // by comic id
	drives map[uint64]*sync.Mutex  // one copy at a time from each
	making sync.WaitGroup          // for tests
}

// NewReadingCopies keeps copies in dir, together no larger than max bytes. It
// takes over what a server before this one left there.
func NewReadingCopies(dir string, max int64) *ReadingCopies {
	c := &ReadingCopies{dir: dir, max: max, copies: map[string]*readingCopy{}, drives: map[uint64]*sync.Mutex{}}
	c.load()
	return c
}

// Sweep throws old copies away, for good.
func (c *ReadingCopies) Sweep() {
	for range time.Tick(readingCopyLook) {
		c.sweep(time.Now())
	}
}

func (c *ReadingCopies) notePath(id string) string {
	return filepath.Join(c.dir, pageThumbName(id)+".json")
}

func (c *ReadingCopies) path(rc *readingCopy) string { return filepath.Join(c.dir, rc.File) }

func (c *ReadingCopies) load() {
	entries, _ := os.ReadDir(c.dir) // none yet
	keep := map[string]bool{}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		note := filepath.Join(c.dir, e.Name())
		var rc readingCopy
		b, err := os.ReadFile(note)
		fi, statErr := os.Stat(note)
		if err != nil || statErr != nil || json.Unmarshal(b, &rc) != nil || rc.File != filepath.Base(rc.File) {
			continue
		}
		rc.used, rc.whole = fi.ModTime(), true
		if note != c.notePath(rc.ID) || fileStamp(c.path(&rc)) != rc.Stamp || time.Since(rc.used) > readingCopyStays {
			continue
		}
		c.copies[rc.ID] = &rc
		keep[e.Name()], keep[rc.File] = true, true
	}
	for _, e := range entries {
		if !keep[e.Name()] && e.Type().IsRegular() {
			os.Remove(filepath.Join(c.dir, e.Name()))
		}
	}
	c.trim(c.max)
}

// of returns the whole copy of a comic, and notes that it is being read.
func (c *ReadingCopies) of(id string) (rc readingCopy, path string, ok bool) {
	if c == nil {
		return rc, "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := c.copies[id]
	if kept == nil || !kept.whole {
		return rc, "", false
	}
	c.useLocked(kept)
	return *kept, c.path(kept), true
}

func (c *ReadingCopies) useLocked(rc *readingCopy) {
	now := time.Now()
	if rc.whole && now.Sub(rc.used) > time.Minute {
		os.Chtimes(c.notePath(rc.ID), now, now)
	}
	rc.used = now
}

// want is called for each page read from the comic's own file at path. It
// returns at once.
func (c *ReadingCopies) want(id string, from *cachedArchive) {
	if c == nil || from.stamp == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if rc := c.copies[id]; rc != nil && rc.From == from.path && rc.Stamp == from.stamp {
		c.useLocked(rc)
		return
	}
	c.dropLocked(id)
	from.mu.RLock()
	_, unpacked := from.reader.(*archive.ExtractedCBRReader)
	from.mu.RUnlock()
	rc := &readingCopy{
		ID: id, From: from.path, Stamp: from.stamp, Unpacked: unpacked, used: time.Now(),
		File: pageThumbName(id) + strings.ToLower(filepath.Ext(from.path)),
	}
	c.copies[id] = rc
	c.making.Go(func() { c.make(rc) })
}

func (c *ReadingCopies) make(rc *readingCopy) {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		log.Printf("reading copies: %v", err)
		return
	}
	dev, ok := deviceOf(rc.From)
	here, okHere := deviceOf(c.dir)
	if !ok || !okHere || dev == here {
		return // on this disk already: a copy wouldn't outlive it
	}
	c.mu.Lock()
	turn := c.drives[dev]
	if turn == nil {
		turn = new(sync.Mutex)
		c.drives[dev] = turn
	}
	c.mu.Unlock()
	turn.Lock()
	defer turn.Unlock()

	c.mu.Lock()
	wanted := c.copies[rc.ID] == rc && time.Since(rc.used) < openComicFor
	if !wanted && c.copies[rc.ID] == rc {
		delete(c.copies, rc.ID) // looked at in passing; a later page asks again
	}
	c.mu.Unlock()
	if !wanted {
		return
	}
	if err := c.copy(rc); err != nil {
		// Not which comic: this is only about one that is being read, maybe privately.
		log.Printf("reading copies: %v", withoutPath(err))
		c.mu.Lock()
		if c.copies[rc.ID] == rc && !errors.Is(err, errNoRoom) {
			delete(c.copies, rc.ID)
		}
		c.mu.Unlock()
		return
	}
	letGo(rc.From) // so that its drive can be ejected
}

// withoutPath is an error without the file it is about.
func withoutPath(err error) error {
	var p *fs.PathError
	if errors.As(err, &p) {
		return fmt.Errorf("%s: %w", p.Op, p.Err)
	}
	return err
}

var errNoRoom = errors.New("not copied while it is read: too large, or the disk is too full")

func (c *ReadingCopies) copy(rc *readingCopy) error {
	in, err := os.Open(rc.From)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	rc.Size = fi.Size() // only make knows of rc until it is whole
	if rc.Size > c.max {
		return errNoRoom
	}
	c.trim(c.max - rc.Size)
	if free, ok := freeSpace(c.dir); !ok || free-rc.Size < readingCopyLeave {
		return errNoRoom
	}
	out, err := os.CreateTemp(c.dir, "part-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name()) // gone already when all went well
	defer out.Close()
	var pages pace // whoever reads goes first
	for err == nil {
		pages.next()
		_, err = io.CopyN(out, in, readingCopyChunk)
	}
	if err != io.EOF {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Chtimes(out.Name(), fi.ModTime(), fi.ModTime()); err != nil {
		return err
	}
	if fileStamp(out.Name()) != rc.Stamp || fileStamp(rc.From) != rc.Stamp {
		return errors.New("it changed while it was copied")
	}
	note, err := json.Marshal(rc)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.copies[rc.ID] != rc {
		return nil // another file took its place meanwhile
	}
	if err := os.Rename(out.Name(), c.path(rc)); err != nil {
		return err
	}
	if err := saveWhole(c.notePath(rc.ID), note); err != nil {
		os.Remove(c.path(rc))
		return err
	}
	rc.whole = true
	return nil
}

func (c *ReadingCopies) dropLocked(id string) {
	rc := c.copies[id]
	if rc == nil {
		return
	}
	delete(c.copies, id)
	if rc.whole {
		letGo(c.path(rc))
		os.Remove(c.path(rc))
		os.Remove(c.notePath(id))
	}
}

func (c *ReadingCopies) drop(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked(id)
}

func (c *ReadingCopies) sweep(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, rc := range c.copies {
		if now.Sub(rc.used) > readingCopyStays {
			c.dropLocked(id)
		}
	}
}

// trim throws copies away until they take no more than limit bytes, the one read
// longest ago first.
func (c *ReadingCopies) trim(limit int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var whole []*readingCopy
	var total int64
	for _, rc := range c.copies {
		if rc.whole {
			whole = append(whole, rc)
			total += rc.Size
		}
	}
	slices.SortFunc(whole, func(a, b *readingCopy) int { return cmp.Compare(a.used.UnixNano(), b.used.UnixNano()) })
	for _, rc := range whole {
		if total <= limit {
			return
		}
		total -= rc.Size
		c.dropLocked(rc.ID)
	}
}

// letGo closes the comic at path when nobody reads from it any more.
func letGo(path string) {
	archiveMu.Lock()
	defer archiveMu.Unlock()
	if c := archiveCache[path]; c != nil {
		c.dropLocked()
	}
}

// comicToRead is where to read a comic from: its file, or the copy made while it
// is read. Only for reading. isCopy says that nothing can be learned from the
// path about where the comic is.
func (s *Server) comicToRead(id string) (path string, isCopy bool, err error) {
	rc, kept, ok := s.Reading.of(id)
	if !ok {
		path, err = s.resolveComicPath(id)
		return path, false, err
	}
	path, now, there := s.fileNow(id)
	if !there {
		// Away, or slow to say. Not one whose folder was taken out of the library.
		if !slices.ContainsFunc(s.comicDirs(), func(root string) bool { return inside(rc.From, root) }) {
			path, err = s.resolveComicPath(id)
			return path, false, err
		}
		return kept, true, nil
	}
	if path != rc.From || now != statStamp(kept) {
		s.Reading.drop(id)
		return path, false, nil
	}
	if rc.Unpacked {
		return path, false, nil
	}
	return kept, true, nil
}

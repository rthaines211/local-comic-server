package writeback

import (
	"bytes"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// leftAfter is how old a half-written file is when nobody can still be writing
// it, another LCS on the same drive neither.
const leftAfter = 24 * time.Hour

var testName = regexp.MustCompile(`^\.gutter-write-test-[0-9]+$`)

// SweepLeftovers deletes the hidden files that LCS left half-written in the
// library folders roots, and in those of st's comics, when it was stopped. Each
// must have a name LCS gives, be a day old, and hold nothing that isn't in the
// comic beside it too: any other stays. between is called before each folder and
// each file that is read, and ends the sweep when it is false. It returns how many
// files went and their bytes.
func SweepLeftovers(st *store.Store, roots []string, between func() bool) (gone int, bytes int64) {
	dirs := map[string]bool{}
	for _, root := range roots {
		if store.RootOffline(root) {
			continue
		}
		dirs[root] = true
		found, _ := os.ReadDir(root)
		for _, d := range found {
			if d.IsDir() && !strings.HasPrefix(d.Name(), ".") {
				dirs[filepath.Join(root, d.Name())] = true
			}
		}
	}
	if st != nil {
		comics, err := st.ComicFolders() // a series can be in a publisher's folder
		if err != nil {
			log.Printf("leftovers: %v", err)
		}
		for _, d := range comics {
			dirs[d] = true
		}
	}
	remove := func(path string) {
		was, err := os.Lstat(path)
		if err != nil || !old(was) {
			return // someone is at it after all
		}
		if err := os.Remove(path); err != nil {
			log.Printf("leftovers: %v", err)
			return
		}
		log.Printf("leftovers: removed %s, which LCS left half-written (%d bytes)", path, was.Size())
		gone++
		bytes += was.Size()
	}
	for dir := range dirs {
		if !between() {
			return gone, bytes
		}
		found, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var half, comics []string
		for _, e := range found {
			switch {
			case archive.IsLeftoverName(e.Name()) || testName.MatchString(e.Name()):
				half = append(half, e.Name())
			case !e.IsDir() && !strings.HasPrefix(e.Name(), "."):
				comics = append(comics, filepath.Join(dir, e.Name()))
			}
		}
		for _, name := range half {
			if !between() {
				return gone, bytes
			}
			path := filepath.Join(dir, name)
			fi, err := os.Lstat(path)
			if err != nil || !old(fi) {
				continue
			}
			if fi.Size() == 0 || archive.IsLeftoverName(name) && archive.AllElsewhere(path, comics) {
				remove(path)
			} else {
				log.Printf("leftovers: %s stays, it may hold something that no comic beside it has", path)
			}
		}
	}
	for _, root := range roots {
		if store.RootOffline(root) {
			continue
		}
		at := filepath.Join(root, OriginalsFolder)
		filepath.WalkDir(at, func(path string, e fs.DirEntry, err error) error {
			if !between() {
				return fs.SkipAll
			}
			if err != nil || e.IsDir() || !strings.HasSuffix(e.Name(), ".part") {
				return nil
			}
			fi, err := e.Info()
			if err != nil || !old(fi) {
				return nil
			}
			whole := strings.TrimSuffix(path, ".part")
			rel, err := filepath.Rel(at, whole)
			if err == nil && (startOf(path, filepath.Join(root, rel)) || startOf(path, whole)) {
				remove(path)
			}
			return nil
		})
	}
	return gone, bytes
}

func old(fi fs.FileInfo) bool {
	return fi.Mode().IsRegular() && time.Since(fi.ModTime()) > leftAfter
}

// startOf reports whether the file at comic begins with all that is in part.
func startOf(part, comic string) bool {
	p, err := os.Open(part)
	if err != nil {
		return false
	}
	defer p.Close()
	c, err := os.Open(comic)
	if err != nil {
		return false
	}
	defer c.Close()
	x, y := make([]byte, 256<<10), make([]byte, 256<<10)
	for {
		n, err := io.ReadFull(p, x)
		if _, cerr := io.ReadFull(c, y[:n]); cerr != nil && n > 0 || !bytes.Equal(x[:n], y[:n]) {
			return false
		}
		if err != nil {
			return err == io.EOF || err == io.ErrUnexpectedEOF
		}
	}
}

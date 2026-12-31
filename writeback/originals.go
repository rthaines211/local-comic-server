package writeback

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/rthaines211/gutter-server/store"
)

// OriginalsFolder is where the comics are kept as they were before LCS first
// wrote into them: in their own library folder, by the same path. The dot keeps
// it out of every scan, an older LCS's too.
const OriginalsFolder = ".lcs-originals"

// spare is what stays free on a disk: LCS doesn't fill it up with originals.
const spare = 2 << 30

// free is the free space on dir's disk, false when that can't be told. Tests
// replace it.
var free = func(dir string) (int64, bool) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil || s.Blocks == 0 {
		return 0, false
	}
	return int64(s.Bavail) * int64(s.Bsize), true
}

var errNoRoom = errors.New("not written, there isn't enough room on the disk to keep the comic as it was")

// keepOriginal puts the comic at path into its library folder's OriginalsFolder.
// A comic of that name that is there already stays, and this one goes beside it.
func keepOriginal(path string) error {
	root, ok := store.RootOf(path)
	if !ok {
		return fmt.Errorf("not written, the comic isn't in a comics folder, so it can't be kept as it was")
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	from, err := os.Stat(path)
	if err != nil {
		return err
	}
	// The comic is written anew beside it, and the copy may take as much again.
	if n, known := free(root); known && n < 2*from.Size()+spare {
		return errNoRoom
	}
	to := filepath.Join(root, OriginalsFolder, rel)
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return fmt.Errorf("not written, the comic can't be kept as it was: %w", err)
	}
	ext := filepath.Ext(to)
	for n, base := 2, strings.TrimSuffix(to, ext); ; n++ {
		if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return err
		}
		to = fmt.Sprintf("%s (%d)%s", base, n, ext)
	}
	// LCS writes a new file and puts it in the old one's place, never into the old
	// one. So a second name for it is a copy that takes no time.
	if os.Link(path, to) == nil {
		return nil
	}
	if err := copyWhole(path, to, from); err != nil {
		return fmt.Errorf("not written, the comic can't be kept as it was: %w", err)
	}
	return nil
}

func copyWhole(from, to string, was fs.FileInfo) (err error) {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	part := to + ".part" // an unfinished one is written over the next time
	out, err := os.Create(part)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(part)
		}
	}()
	n, err := io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if n != was.Size() {
		return errors.New("the comic changed while it was copied")
	}
	os.Chtimes(part, was.ModTime(), was.ModTime())
	return os.Rename(part, to)
}

// Originals counts the comics kept in the library folders dirs and the bytes they
// take, and says where they are. Offline folders are left out.
func Originals(dirs []string) (comics int, bytes int64, folders []string) {
	folders = []string{}
	for _, d := range dirs {
		if store.RootOffline(d) {
			continue
		}
		at, had := filepath.Join(d, OriginalsFolder), comics
		filepath.WalkDir(at, func(_ string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || strings.HasSuffix(e.Name(), ".part") || strings.HasPrefix(e.Name(), ".") {
				return nil
			}
			if fi, err := e.Info(); err == nil {
				comics++
				bytes += fi.Size()
			}
			return nil
		})
		if comics > had {
			folders = append(folders, at)
		}
	}
	return comics, bytes, folders
}

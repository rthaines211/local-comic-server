package server

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/rthaines211/gutter-server/store"
)

// An unmounted share can leave its mount point behind as an empty, readable
// folder, which looks like a library somebody emptied. What gives it away is
// the device: the leftover folder is on the startup disk.

var errRootMoved = errors.New("folder doesn't hold the library it did, its drive looks disconnected")

// deviceOf returns the device id of the volume path is on; a var so a test
// can move a folder to another device.
var deviceOf = func(path string) (uint64, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true // int32 on macOS, uint64 on Linux
}

var (
	rootDevicesMu sync.Mutex
	rootDevices   = map[string]uint64{} // library root -> device it was last seen on
)

// inodeOf returns the inode of a folder; a var so a test can swap the folder.
var inodeOf = func(path string) (uint64, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Ino), true
}

// RecordRootDevices remembers which device each library root is on, at start.
// Folders declared offline are not touched.
//
// The share may have gone away before the start, so what's there now isn't
// simply taken for the library. A device id can't tell, because it changes with
// every mount. The folder's inode can: the leftover folder is another folder
// than the one the last scan read. A root that is another folder, or has
// nothing in it, is not recorded, and the first scan asks checkRootDevice.
func RecordRootDevices(st *store.Store, roots []string) {
	for _, root := range roots {
		if store.RootOffline(root) {
			continue
		}
		ino, ok := inodeOf(root)
		if was, known := st.FolderInode(filepath.Clean(root)); !ok || !known || was != ino || emptyRoot(root) {
			continue
		}
		if dev, ok := deviceOf(root); ok {
			setRootDevice(root, dev)
		}
	}
}

// emptyRoot reports whether a library root holds nothing but hidden files.
func emptyRoot(root string) bool {
	entries, err := os.ReadDir(root)
	return err != nil || !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return !strings.HasPrefix(e.Name(), ".") })
}

func setRootDevice(root string, dev uint64) {
	rootDevicesMu.Lock()
	rootDevices[filepath.Clean(root)] = dev
	rootDevicesMu.Unlock()
}

// checkRootDevice returns the device root is on now, and false when root
// can't be trusted to be the library. A changed or unknown device is accepted when the
// library is there: a drive that was unplugged and plugged back in, or a
// share mounted again, gets a new id.
func checkRootDevice(st *store.Store, root string) (uint64, bool) {
	dev, ok := deviceOf(root)
	if !ok {
		return 0, false
	}
	rootDevicesMu.Lock()
	was, known := rootDevices[filepath.Clean(root)]
	rootDevicesMu.Unlock()
	if (!known || was != dev) && !holdsLibrary(st, root) {
		return dev, false
	}
	setRootDevice(root, dev)
	if ino, ok := inodeOf(root); ok {
		if err := st.SetFolderInode(filepath.Clean(root), ino); err != nil {
			log.Printf("scanner: noting library folder %s: %v", root, err)
		}
	}
	return dev, true
}

// holdsLibrary reports whether most of the series stored under root have
// their folder there. Most, not one: a downloader can write a few folders
// into a leftover mount point.
func holdsLibrary(st *store.Store, root string) bool {
	all, err := st.ListSeries()
	if err != nil {
		return false
	}
	total, there := 0, 0
	listings := map[string][]os.DirEntry{}
	for _, s := range all {
		if r, ok := store.RootOf(s.FolderPath); !ok || r != filepath.Clean(root) {
			continue
		}
		total++
		if store.IsLoose(s.FolderPath) {
			issues, _ := st.ListIssues(s.ID)
			if slices.ContainsFunc(issues, func(i store.Issue) bool {
				dir, err := filepath.Rel(root, store.IssueDir(s.FolderPath, i.ID, i.Filename, i.Root))
				return i.Root == "" && err == nil && existsFold(root, filepath.Join(dir, i.Filename), listings)
			}) {
				there++
			}
			continue
		}
		if rel, err := filepath.Rel(root, s.FolderPath); err == nil && existsFold(root, rel, listings) {
			there++
		}
	}
	spread, err := st.SpreadSeries()
	if err != nil {
		return false
	}
	for _, id := range spread[filepath.Clean(root)] {
		total++
		issues, _ := st.ListIssues(id)
		if slices.ContainsFunc(issues, func(i store.Issue) bool {
			if i.Root != filepath.Clean(root) {
				return false
			}
			rel, err := filepath.Rel(root, filepath.Join(store.IssueDir("", i.ID, i.Filename, i.Root), i.Filename))
			return err == nil && existsFold(root, rel, listings)
		}) {
			there++
		}
	}
	return total == 0 || there*2 > total
}

// existsFold reports whether rel exists under dir, ignoring case and how accents
// are stored: such a folder is still there, and the scan adopts its new spelling.
// listings caches the folders it had to read.
func existsFold(dir, rel string, listings map[string][]os.DirEntry) bool {
	if _, err := os.Stat(filepath.Join(dir, rel)); err == nil {
		return true
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		entries, ok := listings[dir]
		if !ok {
			entries, _ = os.ReadDir(dir) // unreadable: nothing found there
			listings[dir] = entries
		}
		i := slices.IndexFunc(entries, func(e os.DirEntry) bool { return store.FoldName(e.Name()) == store.FoldName(part) })
		if i < 0 {
			return false
		}
		dir = filepath.Join(dir, entries[i].Name())
	}
	return true
}

// A drive or share can also be mounted on a folder inside a library folder.
// While it is, that folder is on another device than the one it is in, which a
// scan notes. Later the folder is found on the same device, empty or with a few
// stray files, or it isn't there: the mount is gone, and its comics aren't
// deleted. The names of such folders are kept in the database, because the
// share can go away while the server is off.

var errMountGone = errors.New("the drive or share that was here looks disconnected")

// inside reports whether path is dir or below it, ignoring case.
func inside(path, dir string) bool {
	path, dir = strings.ToLower(filepath.Clean(path)), strings.ToLower(filepath.Clean(dir))
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// mounted reports whether another drive or share is on folder dir now.
func mounted(dir string) bool {
	dev, ok := deviceOf(dir)
	above, okAbove := deviceOf(filepath.Dir(dir))
	return ok && okAbove && dev != above
}

// lostMounts returns the known inner mounts that are gone. walked holds the
// ones this scan found mounted. One is forgotten when most of its comics are in
// the folder without it (someone copied them over), when it had none, or when
// it is in no library folder any more.
func lostMounts(st *store.Store, walked map[string]uint64, skipped []string) ([]string, error) {
	mounts, err := st.InnerMounts()
	if err != nil {
		return nil, err
	}
	var lost []string
	for _, m := range mounts {
		root, ok := store.RootOf(m)
		if _, on := walked[m]; ok && (on || slices.ContainsFunc(skipped, func(d string) bool { return inside(m, d) })) {
			continue
		}
		if ok && root != m && !linkRemoved(st, m) { // one that became a library folder has checkRootDevice
			here, err := holdsComics(st, root, m)
			if err != nil {
				return nil, err
			}
			if !here {
				lost = append(lost, m)
				continue
			}
		}
		if err := st.ForgetInnerMount(m); err != nil {
			return nil, err
		}
	}
	return lost, nil
}

// linkRemoved reports whether m was a link to another drive that someone took
// away: its drive didn't take it along.
func linkRemoved(st *store.Store, m string) bool {
	if !st.InnerMountLinked(m) {
		return false
	}
	_, err := os.Lstat(m)
	_, above := os.Stat(filepath.Dir(m))
	return errors.Is(err, os.ErrNotExist) && above == nil
}

// holdsComics reports whether most of the comics listed in dir, a folder
// somewhere in root, are there.
func holdsComics(st *store.Store, root, dir string) (bool, error) {
	total, there, err := comicsIn(st, root, dir)
	return err == nil && (total == 0 || there*2 > total), err
}

// comicsIn counts the comics listed in dir, a folder somewhere in root, and those
// of them that are there.
func comicsIn(st *store.Store, root, dir string) (total, there int, err error) {
	all, err := st.ListSeries()
	if err != nil {
		return 0, 0, err
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return 0, 0, err
	}
	listings := map[string][]os.DirEntry{}
	for _, s := range all {
		for _, iss := range issues[s.ID] {
			path := filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename)
			if !inside(path, dir) {
				continue
			}
			total++
			if rel, err := filepath.Rel(root, path); err == nil && existsFold(root, rel, listings) {
				there++
			}
		}
	}
	return total, there, nil
}

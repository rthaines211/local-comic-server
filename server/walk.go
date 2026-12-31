package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/rthaines211/gutter-server/store"
)

// systemFolders are the folders that network drives and Windows keep for
// themselves, in lower case. A deleted comic waits in the bins, and must not
// come back as a series. (The ones with a dot, such as .Trashes, are hidden.)
var systemFolders = map[string]bool{
	"#recycle": true, "#snapshot": true, "@eadir": true, "@tmp": true, // Synology
	"@recycle": true, "@recently-snapshot": true, "@__thumb": true, "network recycle bin": true, // QNAP
	"$recycle.bin": true, "recycler": true, "system volume information": true, "found.000": true, // Windows
	"lost+found":           true, // Linux
	"network trash folder": true, // a Mac on an old share
}

// leftOutFolder reports whether a folder of this name is never looked into.
func leftOutFolder(name string) bool {
	return strings.HasPrefix(name, ".") || systemFolders[strings.ToLower(name)]
}

// inSystemFolder reports whether path is in a system folder of its library folder.
func inSystemFolder(path string) bool {
	root, ok := store.RootOf(path)
	if !ok {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if systemFolders[strings.ToLower(name)] {
			return true
		}
	}
	return false
}

func isLink(m fs.FileMode) bool { return m&fs.ModeSymlink != 0 }

// libraryWalk goes through the folders of a library. A folder that is a link is
// followed too, as if its contents were there, with two limits that also end
// every loop: a folder is only gone through once, where it really is if that is
// in the library, and a link to a folder that has the library in it is ignored.
type libraryWalk struct {
	// visit is called for each folder, those above it first, with its path in
	// the library. It returns whether to look into it.
	visit func(dir, name string) bool
	// failed is told about a folder that can't be read.
	failed func(dir string, err error)
	// unfollowed is told about a link to a folder that isn't gone through. err is
	// nil when that is as it should be: the folder is listed elsewhere.
	unfollowed func(dir string, err error)

	following bool // a link

	links []string            // found on the way, to be followed at the end
	seen  map[string][]string // the folders gone through, by comicKey
	roots []string            // library folders, where they really are
	away  []string            // the ones that this scan leaves alone
}

// folders goes through dir, which really is at real.
func (w *libraryWalk) folders(dir, real string) {
	key := comicKey(real)
	w.seen[key] = append(w.seen[key], real)
	entries, err := os.ReadDir(real)
	if err != nil {
		w.failed(dir, err)
		return
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch {
		case e.IsDir():
			if at := filepath.Join(real, e.Name()); !(w.following && w.been(at)) && w.visit(path, e.Name()) {
				w.folders(path, at)
			}
		case isLink(e.Type()) && !leftOutFolder(e.Name()) && !comicExts[strings.ToLower(filepath.Ext(e.Name()))]:
			w.links = append(w.links, path)
		}
	}
}

// follow goes through the links found so far, and the ones in them. The real
// folders of the whole library come first.
func (w *libraryWalk) follow() {
	w.following = true
	for len(w.links) > 0 {
		link := w.links[0]
		w.links = w.links[1:]
		real, err := filepath.EvalSymlinks(link)
		var fi fs.FileInfo
		if err == nil {
			fi, err = os.Stat(real)
		}
		switch {
		case err != nil:
			w.unfollowed(link, err)
			continue
		case !fi.IsDir() || w.been(real):
			continue
		}
		skip := false
		for _, root := range w.roots {
			skip = skip || inside(root, real)
		}
		if skip {
			w.unfollowed(link, nil)
			continue
		}
		for _, root := range w.away {
			skip = skip || inside(real, root)
		}
		if skip {
			w.unfollowed(link, errRootOffline)
			continue
		}
		if w.visit(link, filepath.Base(link)) {
			w.folders(link, real)
		}
	}
}

// been reports whether the folder at real was gone through. The link that leads
// to it can be spelled another way, on a disk that ignores case.
func (w *libraryWalk) been(real string) bool {
	for _, was := range w.seen[comicKey(real)] {
		if was == real {
			return true
		}
		a, errA := os.Stat(was)
		b, errB := os.Stat(real)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			return true
		}
	}
	return false
}

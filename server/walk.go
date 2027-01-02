package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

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

// A folder with one of these files in it is left out, with all that is in it.
// TextEdit puts .txt behind the name someone types.
var ignoreFiles = []string{".lcsignore", ".lcsignore.txt"}

// asksToBeLeftOut reports whether a folder with these entries is left out.
func asksToBeLeftOut(entries []fs.DirEntry) bool {
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return !e.IsDir() && slices.Contains(ignoreFiles, e.Name()) })
}

// leftOutBy is the ignore file that keeps path, in library folder root, out of
// the library: one in the folder itself or in a folder above it. "" for none.
func leftOutBy(root, path string) string {
	for dir := path; inside(dir, root); dir = filepath.Dir(dir) {
		for _, name := range ignoreFiles {
			if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && !fi.IsDir() {
				return filepath.Join(dir, name)
			}
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return ""
}

func isLink(m fs.FileMode) bool { return m&fs.ModeSymlink != 0 }

// rootsReally has where each library folder really was when a scan last read it.
var rootsReally sync.Map

// wasAt is where root really is, for one that isn't read now. It isn't asked:
// a drive that went away can make whoever asks wait.
func wasAt(root string) string {
	if at, ok := rootsReally.Load(root); ok {
		return at.(string)
	}
	return root
}

// libraryWalk goes through the folders of a library. A folder that is a link is
// followed too, as if its contents were there, with two limits that also end
// every loop: a folder is only gone through once, where it really is if that is
// in the library, and a link to a folder that has the library in it is ignored.
type libraryWalk struct {
	// enter is asked for each folder, by its path in the library and its name,
	// whether to look into it.
	enter func(dir, name string) bool
	// visit is then told what is in it, those above it first. It returns whether
	// to go on into the folders in it. Each folder is read once: on a network
	// share that is what takes the time.
	visit func(dir string, entries []fs.DirEntry) bool
	// failed is told about a folder that can't be read.
	failed func(dir string, err error)
	// unfollowed is told about a link to a folder that isn't gone through. err is
	// nil when that is as it should be: the folder is listed elsewhere.
	unfollowed func(dir string, err error)

	following bool // a link
	linked    bool // a folder outside the library was gone through

	links []string            // found on the way, to be followed at the end
	files []string            // the ones that can be Finder aliases
	seen  map[string][]string // the folders gone through, by comicKey
	roots []string            // library folders, where they really are
	away  []string            // the ones that this scan leaves alone
}

// folder goes through dir, which really is at real.
func (w *libraryWalk) folder(dir, real string) {
	entries, err := readComicDir(dir)
	if err != nil {
		w.failed(dir, err)
	}
	w.contents(dir, real, entries, err == nil)
}

// contents is folder for one that has been read.
func (w *libraryWalk) contents(dir, real string, entries []fs.DirEntry, ok bool) {
	key := comicKey(real)
	w.seen[key] = append(w.seen[key], real)
	if !ok || !w.visit(dir, entries) {
		return
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch {
		case e.IsDir():
			if at := filepath.Join(real, e.Name()); !(w.following && w.been(at)) && w.enter(path, e.Name()) {
				w.folder(path, at)
			}
		case isLink(e.Type()) && !leftOutFolder(e.Name()) && !isComicName(e.Name()):
			w.links = append(w.links, path)
		case followsAliases && e.Type().IsRegular() && maybeAlias(e.Name()):
			w.files = append(w.files, path)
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
		if w.enter(link, filepath.Base(link)) {
			w.linked = true
			w.folder(link, real)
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

package server

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/macbridge"
	"github.com/rthaines211/gutter-server/store"
)

// On a Mac people make aliases in the Finder where others make links. An alias
// is a file that only macOS can read, so the folder it leads to is made a
// library folder of its own (store/aliases.go).

// Vars for tests on other systems.
var (
	followsAliases = macbridge.FollowsAliases
	resolveAlias   = macbridge.ResolveAlias
)

const aliasTime = 10 * time.Second

var errAliasSlow = errors.New("its drive isn't responding")

// errScanAgain: the aliases changed, so the library has other folders now.
var errScanAgain = errors.New("scan again: other folders")

// aliasTurns is how often a scan starts over for that. Behind an alias there can
// be another one.
const aliasTurns = 5

// notAlias are the endings of files that lie beside comics, which spares a look
// into each. A folder can have a dot in its name too ("Vol. 2").
var notAlias = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".xml": true, ".json": true, ".txt": true, ".nfo": true,
	".sfv": true, ".md5": true, ".db": true, ".ini": true, ".url": true, ".webloc": true, ".html": true, ".htm": true, ".md": true,
	".rtf": true, ".doc": true, ".docx": true, ".opf": true, ".mobi": true, ".azw3": true, ".7z": true, ".tar": true, ".gz": true,
	".mp3": true, ".m4a": true, ".m4b": true, ".mp4": true, ".mkv": true, ".avi": true, ".torrent": true, ".par2": true, ".dmg": true,
	".part": true, ".crdownload": true, ".tmp": true, ".psd": true, ".tif": true, ".tiff": true, ".bmp": true, ".svg": true,
}

// maybeAlias reports whether a file of this name can be an alias to a folder.
func maybeAlias(name string) bool {
	return !strings.HasPrefix(name, ".") && !isComicName(name) && !notAlias[strings.ToLower(filepath.Ext(name))]
}

// isAlias reports whether the file at path is a Finder alias.
func isAlias(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	_, err = io.ReadFull(f, head)
	return err == nil && bytes.Equal(head, []byte("book\x00\x00\x00\x00mark\x00\x00\x00\x00"))
}

// aliasTarget is the folder that the alias at path leads to; "" for a file.
func aliasTarget(path string) (string, error) {
	type result struct {
		dir string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		to, err := resolveAlias(path)
		if err == nil {
			var fi fs.FileInfo
			if fi, err = os.Stat(to); err == nil && !fi.IsDir() {
				to = ""
			}
		}
		ch <- result{to, err}
	}()
	select {
	case r := <-ch:
		return r.dir, r.err
	case <-time.After(aliasTime):
		return "", errAliasSlow
	}
}

// followAliases works out which folders the aliases found in a walk lead to.
// changed says that they aren't the ones the walk went by. unseen reports
// whether the walk couldn't look at a place; the aliases there stay.
func followAliases(st *store.Store, chosen, found []string, unseen func(path string) bool) (changed bool, err error) {
	was, err := st.Aliases()
	if err != nil {
		return false, err
	}
	real := func(dir string) string {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return r
		}
		return dir
	}
	var library []string
	for _, d := range chosen {
		library = append(library, real(d))
	}
	now := map[string]string{}
	for path, target := range was {
		if unseen(path) {
			now[path] = target
		}
	}
	for _, path := range found {
		if !isAlias(path) {
			continue
		}
		dir, err := aliasTarget(path)
		if err != nil {
			if target := was[path]; target != "" {
				now[path] = target // away; the scan says so and keeps its series
			} else {
				log.Printf("scanner: not following the alias %s: %v", path, err)
			}
			continue
		}
		if dir == "" {
			continue // to a file
		}
		dir = filepath.Clean(dir)
		at := real(dir)
		switch {
		case slices.ContainsFunc(library, func(l string) bool { return inside(at, l) }):
			// Its comics are listed where they are.
		case slices.ContainsFunc(library, func(l string) bool { return inside(l, at) }):
			log.Printf("scanner: not following the alias %s: the library is in the folder it leads to", path)
		case slices.ContainsFunc(strings.Split(at, string(filepath.Separator)), func(n string) bool { return n != "" && leftOutFolder(n) }):
			log.Printf("scanner: not following the alias %s: it leads to %s, a hidden folder or a bin", path, dir)
		default:
			now[path] = dir
		}
	}
	if maps.Equal(was, now) {
		return false, nil
	}
	for path, dir := range now {
		if was[path] != dir {
			log.Printf("scanner: following the alias %s to %s", path, dir)
		}
	}
	return true, st.SaveAliases(now)
}

// aliasText says what an alias does or doesn't do for the library.
func (s *Server) aliasText(path string) string {
	if !followsAliases {
		return "This is an alias from a Mac's Finder, and only LCS on a Mac can follow those. Add the folder it leads to to LCS, or put the comics here."
	}
	if m, err := s.Store.Aliases(); err == nil && m[path] != "" {
		return "This is an alias, and LCS lists the comics in the folder it leads to: " + m[path] + "."
	}
	switch dir, err := aliasTarget(path); {
	case err != nil:
		return "This is an alias, and what it leads to isn't there. If that is on another drive, connect it and scan again."
	case dir == "":
		return "This is an alias to a file. LCS follows only aliases to folders. Put the comic itself here."
	default:
		return "This is an alias to " + dir + ". If that is in your library already, its comics are listed there. If not, scan again."
	}
}

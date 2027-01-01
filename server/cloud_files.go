package server

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// cloudWait is how long someone who opens a comic waits for its download, before
// they are told to try again; a var for tests.
var cloudWait = 15 * time.Second

// bringHere is for a comic that someone opens: the only reading that downloads.
func bringHere(path string) error { return incloud.Fetch(path, cloudWait) }

func inCloudText(path string) string {
	return fmt.Sprintf("This comic is only in %s. LCS downloads it when you open it, so try again in a moment.", incloud.Name(path))
}

// cloudFiles are the comics a scan found whose files aren't on this disk, in the
// library or not.
type cloudFiles []string

// note adds the ones of dir's comics that are, and comics that dir only has as
// the placeholders of an older macOS.
func (c *cloudFiles) placeholders(dir string, entries []fs.DirEntry) {
	for _, e := range entries {
		if name, ok := incloud.Placeholder(e.Name()); ok && isComicName(name) {
			*c = append(*c, filepath.Join(dir, name))
		}
	}
}

// folders is what to tell about them: for each library folder the folder that
// has them all.
func (c cloudFiles) folders() []admin.CloudFolder {
	byRoot := map[string][]string{}
	var roots []string
	for _, path := range c {
		root := rootOf(path)
		if byRoot[root] == nil {
			roots = append(roots, root)
		}
		byRoot[root] = append(byRoot[root], path)
	}
	slices.Sort(roots)
	out := []admin.CloudFolder{}
	for _, root := range roots {
		dir := filepath.Dir(byRoot[root][0])
		for _, path := range byRoot[root] {
			for !inside(path, dir) {
				dir = filepath.Dir(dir)
			}
		}
		n := len(byRoot[root])
		are, them := fmt.Sprintf("%d comics here are", n), "them"
		if n == 1 {
			are, them = "1 comic here is", "it"
		}
		out = append(out, admin.CloudFolder{Path: dir, Comics: n, Text: fmt.Sprintf(
			"%s only in %s, not on this Mac. LCS doesn't download %s by itself. "+
				"In Finder, right-click the folder and choose Download Now or Keep Downloaded, then scan again.",
			are, incloud.Name(dir), them)})
	}
	return out
}

// mustLookInto reports whether a file's name doesn't say that it's a comic. One
// that is only in the cloud can't be looked into, so it is listed only when it
// was before.
func mustLookInto(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		return !listAllPDFs
	case ".epub":
		return true
	}
	return packedExts[strings.ToLower(filepath.Ext(name))]
}

// readBefore reports whether LCS has read this comic, so that what it knows of it
// isn't to be replaced by nothing.
func readBefore(st *store.Store, id string) bool {
	was, problem, err := st.FileRead(id)
	return err == nil && was.Size > 0 && problem != whyInCloud
}

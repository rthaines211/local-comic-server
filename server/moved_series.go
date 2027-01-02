package server

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/store"
)

// Ids are made from paths, so a series folder renamed or moved in Finder looks
// like one series gone and another one new. This file recognizes it by its
// comics (files of the same sizes) and moves what the database holds to
// the new folder's ids, before the scan would start over with an empty series.

// fileSizes is the size of every comic a scan has seen, by comicKey of its path.
type fileSizes map[string]int64

// comicKey is the path as disks that ignore case compare it.
func comicKey(path string) string { return strings.ToLower(filepath.Clean(path)) }

// add notes the comics listed in dir. One that can't be asked counts as seen,
// with no size. times gets when each was last changed. It returns the ones that
// are only in a cloud.
func (fs fileSizes) add(dir string, comics []string, times map[string]int64) (inCloud []string) {
	for _, c := range comics {
		path := filepath.Join(dir, c)
		var size int64
		if fi, err := os.Stat(path); err == nil {
			size = fi.Size()
			times[comicKey(path)] = fi.ModTime().UnixMilli()
			if incloud.OnlyThere(path, fi) {
				inCloud = append(inCloud, path)
			}
		}
		fs[comicKey(path)] = size
	}
	return inCloud
}

func (fs fileSizes) of(f comicFile) int64 { return fs[comicKey(filepath.Join(f.dir, f.name))] }

// sameSize reports whether two sizes can be of one file; 0 is not known.
func sameSize(a, b int64) bool { return a == 0 || b == 0 || a == b }

// movedFrom is a series that isn't where it was: a row, or one removed earlier
// that is still kept.
type movedFrom struct {
	id, folder string
	issues     []store.IssueFile
}

// followMoves finds the series among entries whose folder was renamed or moved
// since the last scan, or whose comics all have other names, and moves their
// rows. Only a whole series is followed:
// none of its comics may be where they were, and more than half of them must be
// in the new folder, where they are at least half of what's there. A comic that
// still has a file in its place must be as old as the new one, as in
// followRenames.
func followMoves(st *store.Store, ids scanIDs, sizes fileSizes, times map[string]int64, entries []seriesEntry, coverDir string, protected func(*store.Series) bool, note func(string)) error {
	all, err := st.ListSeries()
	if err != nil {
		return err
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return err
	}
	rows := make(map[string]*store.Series, len(all))
	byFolder := make(map[string]string, len(all))
	inPlace := map[string]bool{}
	for i := range all {
		s := &all[i]
		rows[s.ID] = s
		byFolder[s.FolderPath] = s.ID
		for _, iss := range issues[s.ID] {
			size, seen := sizes[comicKey(filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename))]
			if seen && sameSize(size, iss.Size) {
				inPlace[s.ID] = true
				break
			}
		}
	}

	// The folders that aren't the row's they'd get.
	type newFolder struct {
		seriesEntry
		id    string
		files []comicFile
	}
	var open []newFolder
	holders := map[int64][]int{} // size -> indexes in open
	for _, e := range entries {
		id := ids.of(e)
		s := rows[id]
		if s != nil && (inPlace[id] || protected(s)) {
			continue
		}
		if has, ok := byFolder[e.dir]; ok && has != id {
			continue // listed under another id; two rows can't have one folder
		}
		files := e.files(quietly)
		if s != nil && holdsItsIssues(files, sizes, issues[id]) {
			continue // another library folder, same ids: the scan handles that
		}
		for _, f := range files {
			k := sizes.of(f)
			if at := holders[k]; k > 0 && (len(at) == 0 || at[len(at)-1] != len(open)) {
				holders[k] = append(at, len(open))
			}
		}
		open = append(open, newFolder{e, id, files})
	}
	if len(open) == 0 {
		return nil
	}

	// canBe reports whether a file as large as an issue of folder can be it.
	canBe := func(folder string, iss store.IssueFile, f comicFile) bool {
		was := filepath.Join(store.IssueDir(folder, iss.ID, iss.Filename, iss.Root), iss.Filename)
		_, seen := sizes[comicKey(was)]
		return !seen || iss.MTime == 0 || times[comicKey(filepath.Join(f.dir, f.name))] == iss.MTime
	}

	taken := make([]bool, len(open))
	type match struct {
		from movedFrom
		to   int
		n    int
	}
	// pair gives each of the series the folder with most of its comics, the
	// clearest first.
	pair := func(froms []movedFrom) []match {
		var found []match
		for _, from := range froms {
			n := map[int]int{}
			for _, iss := range from.issues {
				if iss.Size == 0 {
					continue
				}
				for _, i := range holders[iss.Size] {
					if slices.ContainsFunc(open[i].files, func(f comicFile) bool {
						return sizes.of(f) == iss.Size && canBe(from.folder, iss, f)
					}) {
						n[i]++
					}
				}
			}
			for i, c := range n {
				if c*2 > len(from.issues) && c*2 >= len(open[i].files) {
					found = append(found, match{from, i, c})
				}
			}
		}
		sort.Slice(found, func(i, j int) bool {
			a, b := found[i], found[j]
			if a.n != b.n {
				return a.n > b.n
			}
			if a.from.folder != b.from.folder {
				return a.from.folder < b.from.folder
			}
			return open[a.to].dir < open[b.to].dir
		})
		var out []match
		used := map[string]bool{}
		for _, m := range found {
			if !used[m.from.folder] && !taken[m.to] {
				used[m.from.folder], taken[m.to] = true, true
				out = append(out, m)
			}
		}
		return out
	}

	var gone []movedFrom
	for i := range all {
		s := &all[i]
		if !inPlace[s.ID] && len(issues[s.ID]) > 0 && !protected(s) {
			gone = append(gone, movedFrom{s.ID, s.FolderPath, issues[s.ID]})
		}
	}
	matches := pair(gone)

	// Then the ones that left the library in an earlier scan.
	kept, err := st.ListRemoved()
	if err != nil {
		return err
	}
	var away []movedFrom
	for _, r := range kept {
		if rows[r.ID] == nil && len(r.Issues) > 0 {
			away = append(away, movedFrom{r.ID, r.Folder, r.Issues})
		}
	}
	for _, m := range pair(away) {
		done, err := st.RestoreRemoved(m.from.folder)
		if err != nil {
			return err
		}
		if !done {
			continue
		}
		if rows[m.from.id], err = st.GetSeries(m.from.id); err != nil {
			return err
		}
		matches = append(matches, m)
	}
	if len(matches) == 0 {
		return nil
	}

	moving := map[string]bool{}
	for _, m := range matches {
		moving[m.from.id] = true
	}
	var moves []store.SeriesMove
	var inTheWay []string
	for _, m := range matches {
		to := open[m.to]
		if rows[to.id] != nil && !moving[to.id] {
			inTheWay = append(inTheWay, to.id) // its comics are gone
		}
		s := rows[m.from.id]
		name := store.NameAfterRename(s, to.name)
		first := to.files[0]
		cover, _ := filepath.Rel(first.root, filepath.Join(first.dir, first.name))
		moves = append(moves, store.SeriesMove{
			From: s.ID, To: to.id, Folder: to.dir, Name: name, Cover: cover,
			Issues: pairComics(s.FolderPath, m.from.issues, to.seriesEntry, to.files, sizes, canBe),
		})
		if s.FolderPath == to.dir {
			note(fmt.Sprintf("the comics in %s have other names now, keeping their matches and reading progress", to.comicsDir()))
			continue
		}
		note(fmt.Sprintf("%s is in %s now, keeping its matches and reading progress", store.DiskFolder(s.FolderPath), to.comicsDir()))
	}
	if err := st.RemoveSeries(inTheWay, time.Now()); err != nil {
		return err
	}
	if err := st.MoveSeries(moves); err != nil {
		return err
	}
	if coverDir != "" {
		moveCovers(coverDir, moves)
	}
	return nil
}

// holdsItsIssues reports whether any of files is one of the series' issues.
func holdsItsIssues(files []comicFile, sizes fileSizes, issues []store.IssueFile) bool {
	had := make(map[string]int64, len(issues))
	for _, iss := range issues {
		had[iss.ID] = iss.Size
	}
	for _, f := range files {
		if size, ok := had[f.id()]; ok && sameSize(size, sizes.of(f)) {
			return true
		}
	}
	return false
}

// pairComics finds each issue's file in the new folder: the same name and size,
// in the same volume folder if there are several, else the same size, else the
// same place in the folder (LCS or a tagger wrote details into the file since).
func pairComics(oldFolder string, issues []store.IssueFile, to seriesEntry, files []comicFile, sizes fileSizes, canBe func(string, store.IssueFile, comicFile) bool) []store.IDPair {
	within := func(folder, dir string) string {
		rel, err := filepath.Rel(folder, dir)
		if err != nil {
			return ""
		}
		return strings.ToLower(rel)
	}
	samePlace := func(iss store.IssueFile, f comicFile) bool {
		return within(store.DiskFolder(oldFolder), store.IssueDir(oldFolder, iss.ID, iss.Filename, iss.Root)) == within(to.comicsDir(), f.dir)
	}
	sameContents := func(iss store.IssueFile, f comicFile) bool {
		return iss.Size > 0 && sizes.of(f) == iss.Size && canBe(oldFolder, iss, f)
	}

	pairs := make([]store.IDPair, 0, len(issues))
	take := func(iss store.IssueFile, f comicFile) {
		pairs = append(pairs, store.IDPair{Old: iss.ID, New: f.id(), Filename: f.name})
	}
	byName := func(same func(iss store.IssueFile, f comicFile) bool) {
		named := map[string][]int{}
		for i, f := range files {
			named[strings.ToLower(f.name)] = append(named[strings.ToLower(f.name)], i)
		}
		used := make([]bool, len(files))
		var still []store.IssueFile
	next:
		for _, iss := range issues {
			for _, i := range named[strings.ToLower(iss.Filename)] {
				if !used[i] && same(iss, files[i]) {
					used[i] = true
					take(iss, files[i])
					continue next
				}
			}
			still = append(still, iss)
		}
		issues, files = still, without(files, used)
	}

	byName(func(iss store.IssueFile, f comicFile) bool { return sameContents(iss, f) && samePlace(iss, f) })
	byName(sameContents)
	gone, used := make([]bool, len(issues)), make([]bool, len(files))
	for _, p := range pairBySize(issues, files, sizes, func(i, j int) bool { return samePlace(issues[i], files[j]) }, func(i, j int) bool { return canBe(oldFolder, issues[i], files[j]) }) {
		gone[p[0]], used[p[1]] = true, true
		take(issues[p[0]], files[p[1]])
	}
	issues, files = without(issues, gone), without(files, used)
	byName(samePlace)
	return pairs
}

// without returns the items that aren't marked, in their order.
func without[T any](items []T, marked []bool) []T {
	var out []T
	for i, it := range items {
		if !marked[i] {
			out = append(out, it)
		}
	}
	return out
}

// moveCovers gives the series' cover pictures their new names, since a scan
// that finds nothing changed makes none, and drops the comics', which are made
// again when asked for.
func moveCovers(coverDir string, moves []store.SeriesMove) {
	path := func(kind, id string) string { return filepath.Join(coverDir, store.CoverFile(kind, id)) }
	for _, m := range moves { // aside first: folders can trade names
		os.Rename(path("series", m.From), path("moving", m.From))
		for _, p := range m.Issues {
			os.Remove(path("comic", p.Old))
			os.Remove(path("comic", p.New)) // of what was there before
		}
	}
	for _, m := range moves {
		os.Remove(path("series", m.To))
		os.Rename(path("moving", m.From), path("series", m.To))
	}
}

// noteFiles saves the size and time each listed comic has now, for the next
// scan's followMoves and for ReadFileDetails.
func noteFiles(st *store.Store, sizes fileSizes, times map[string]int64, entries []seriesEntry) error {
	stored, err := st.ListIssueFiles()
	if err != nil {
		return err
	}
	had := map[string]store.FileStamp{}
	for _, list := range stored {
		for _, iss := range list {
			had[iss.ID] = store.FileStamp{Size: iss.Size, MTime: iss.MTime}
		}
	}
	changed := map[string]store.FileStamp{}
	for _, e := range entries {
		for _, f := range e.files(quietly) {
			id := f.id()
			now := store.FileStamp{Size: sizes.of(f), MTime: times[comicKey(filepath.Join(f.dir, f.name))]}
			if now.Size > 0 {
				if was, ok := had[id]; ok && was != now {
					changed[id] = now
				}
			}
		}
	}
	return st.SetIssueStamps(changed)
}

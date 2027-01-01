package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// followRenames finds the comics whose file was renamed, or moved to another
// series, since the last scan, and moves what the database holds by comic id to
// their new ids. A comic is known by its file's size to the byte: a file that
// isn't where it was, and one that wasn't there before, are the same comic when
// it is the same. followMoves has done the series that moved whole.
//
// When there is still a file where the comic was, it likely is the same one with its
// details written into it. Then the new file must also be as old as the comic was,
// which a renamed one is.
//
// It returns the series that gained or lost a comic, which the scan must go
// through, and those of them that it made for it.
func followRenames(st *store.Store, ids scanIDs, sizes fileSizes, times map[string]int64, entries []seriesEntry, coverDir string, protected func(*store.Series) bool, note func(string)) (touched, made map[string]bool, err error) {
	all, err := st.ListSeries()
	if err != nil {
		return nil, nil, err
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return nil, nil, err
	}

	// The comics that aren't where they were.
	rows := make(map[string]*store.Series, len(all))
	byFolder := make(map[string]string, len(all))
	inPlace := map[string]store.IssueFile{} // by comicKey
	seriesOf := map[string]string{}         // of each comic
	var gone []store.IssueFile
	var goneFrom []string // the series of each
	var changed []bool    // there is still a file
	for i := range all {
		s := &all[i]
		rows[s.ID] = s
		byFolder[s.FolderPath] = s.ID
		guarded := protected(s)
		for _, iss := range issues[s.ID] {
			seriesOf[iss.ID] = s.ID
			key := comicKey(filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename))
			if size, seen := sizes[key]; guarded || seen && sameSize(size, iss.Size) {
				inPlace[key] = iss
			} else if iss.Size > 0 {
				gone = append(gone, iss)
				goneFrom = append(goneFrom, s.ID)
				changed = append(changed, seen && iss.MTime > 0)
			}
		}
	}

	touched, made = map[string]bool{}, map[string]bool{}
	// ready makes sure that series id has a row: a comic needs a series to be
	// in, and the scan fills it in later. Its comics were here before, in series
	// from, so it is as old as that one.
	ready := func(id string, e seriesEntry, from string) bool {
		if rows[id] != nil || made[id] {
			return true
		}
		if err := st.UpsertSeries(store.Series{ID: id, Name: store.SeriesName(e.name), FolderPath: e.dir, CreatedAt: rows[from].CreatedAt}); err != nil {
			log.Printf("scanner: making %s: %v", id, err)
			return false
		}
		made[id] = true
		return true
	}
	rootIn := func(id string, e seriesEntry, f comicFile) string {
		dir := e.dir
		if rows[id] != nil {
			dir = rows[id].FolderPath
		}
		if root, _ := store.RootOf(dir); root == f.root {
			return ""
		}
		return f.root
	}

	// The files that no comic was in.
	var moves []store.ComicMove
	var fresh []comicFile
	var freshIn []int // the entry of each
	for i, e := range entries {
		id := ids.of(e)
		if has, ok := byFolder[e.dir]; ok && has != id {
			continue // listed under another id; two rows can't have one folder
		}
		if s := rows[id]; s != nil && protected(s) {
			continue
		}
		for _, f := range e.files(quietly) {
			iss, ok := inPlace[comicKey(filepath.Join(f.dir, f.name))]
			switch {
			case !ok:
				if sizes.of(f) > 0 {
					fresh = append(fresh, f)
					freshIn = append(freshIn, i)
				}
			case iss.Filename != f.name && rows[id] != nil && store.IssueDir(rows[id].FolderPath, iss.ID, iss.Filename, iss.Root) == f.dir:
				// Only capitals changed, on a disk that ignores them. A folder
				// whose own did is adoptCase's.
				moves = append(moves, store.ComicMove{Old: iss.ID, New: f.id(), Filename: f.name, From: id, To: id, Root: iss.Root})
			case iss.Filename == f.name && iss.ID != f.id():
				// The file is where it was, and its library folder is another one.
				if s := rows[seriesOf[iss.ID]]; !protected(s) && store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root) == f.dir && ready(id, e, s.ID) {
					moves = append(moves, store.ComicMove{Old: iss.ID, New: f.id(), Filename: f.name, From: s.ID, To: id, Root: rootIn(id, e, f)})
				}
			}
		}
	}

	sameSeries := func(g, f int) bool { return goneFrom[g] == ids.of(entries[freshIn[f]]) }
	canBe := func(g, f int) bool {
		return !changed[g] || times[comicKey(fresh[f].path())] == gone[g].MTime
	}
	for _, p := range pairBySize(gone, fresh, sizes, sameSeries, canBe) {
		iss, f, e := gone[p[0]], fresh[p[1]], entries[freshIn[p[1]]]
		to := ids.of(e)
		if !ready(to, e, goneFrom[p[0]]) {
			continue
		}
		moves = append(moves, store.ComicMove{Old: iss.ID, New: f.id(), Filename: f.name, From: goneFrom[p[0]], To: to, Root: rootIn(to, e, f)})
	}
	if len(moves) == 0 {
		return nil, nil, nil
	}
	names := map[string]string{} // id -> filename
	for _, list := range issues {
		for _, iss := range list {
			names[iss.ID] = iss.Filename
		}
	}
	titles := map[string]string{} // series id -> its folder's name
	for id, s := range rows {
		titles[id] = store.FolderTitle(s.FolderPath)
	}
	for _, e := range entries {
		titles[ids.of(e)] = e.name
	}
	for i := range moves {
		m := &moves[i]
		// The scan took the number from the name, so a new name can change it. A
		// typed one stays.
		m.WasNumber, _ = parse.IssueNumber(names[m.Old], titles[m.From])
		m.Number, _ = parse.IssueNumber(m.Filename, titles[m.To])
	}
	if err := st.MoveComics(moves); err != nil {
		return nil, nil, err
	}
	for _, m := range moves {
		touched[m.From], touched[m.To] = true, true
		if m.From == m.To {
			note(fmt.Sprintf("%s is called %s now, keeping its match and reading progress", names[m.Old], m.Filename))
		} else {
			note(fmt.Sprintf("%s is %s in another series now, keeping its match and reading progress", names[m.Old], m.Filename))
		}
		if coverDir != "" { // made again when asked for
			for _, id := range []string{m.Old, m.New} {
				os.Remove(filepath.Join(coverDir, store.CoverFile("comic", id)))
				os.RemoveAll(pageThumbDir(coverDir, id))
			}
		}
	}
	return touched, made, nil
}

func nameNumber(filename string) string {
	n, _ := parse.IssueNumber(filename, "")
	return n
}

// pairBySize pairs issues with files of the same size, as indexes. When several
// have one size (copies of a comic), the same number in the same series goes
// first, then the same number, then the same series. canBe, if any, rules pairs out.
func pairBySize(issues []store.IssueFile, files []comicFile, sizes fileSizes, sameSeries, canBe func(issue, file int) bool) [][2]int {
	bySize := map[int64][]int{}
	for i, f := range files {
		if size := sizes.of(f); size > 0 {
			bySize[size] = append(bySize[size], i)
		}
	}
	paired := make([]bool, len(issues))
	taken := make([]bool, len(files))
	var out [][2]int
	for _, want := range []struct{ number, series bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
	next:
		for i, iss := range issues {
			if paired[i] || len(bySize[iss.Size]) == 0 {
				continue
			}
			for _, j := range bySize[iss.Size] {
				if taken[j] || canBe != nil && !canBe(i, j) || want.series && !sameSeries(i, j) ||
					want.number && nameNumber(iss.Filename) != nameNumber(files[j].name) {
					continue
				}
				paired[i], taken[j] = true, true
				out = append(out, [2]int{i, j})
				continue next
			}
		}
	}
	return out
}

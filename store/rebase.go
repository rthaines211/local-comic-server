package store

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Issue and series ids hold a path relative to a library folder, so they
// change when the library folder a comic belongs to does: by adding a folder
// that is inside another one, or removing either of the two. This file keeps
// the ids where it can and moves the rows to the new ones where it can't.

// UseLibraryRoots registers dirs as the library folders, leaving out those
// that are inside another: their comics are found through the outer one.
//
// One stays a library folder of its own when its series are already listed
// that way (it was added before the outer one), because new ids would cost a
// device its downloads, and while it is offline, so that nothing opens it.
//
// The folders that aliases lead to count too.
func (s *Store) UseLibraryRoots(dirs []string) error {
	dirs = s.WithAliases(dirs)
	var clean []string
	for _, d := range dirs {
		if d = filepath.Clean(d); !slices.Contains(clean, d) {
			clean = append(clean, d)
		}
	}
	inner := func(d string) bool {
		return slices.ContainsFunc(clean, func(o string) bool { return o != d && within(d, o) })
	}
	if !slices.ContainsFunc(clean, inner) {
		SetLibraryRoots(clean)
		return nil
	}
	based, err := s.seriesRoots()
	if err != nil {
		SetLibraryRoots(clean)
		return err
	}
	own := map[string]bool{}
	for _, b := range based {
		own[b.root] = true
	}
	spread, err := s.SpreadSeries()
	if err != nil {
		SetLibraryRoots(clean)
		return err
	}
	for root := range spread {
		own[root] = true
	}
	var roots []string
	for _, d := range clean {
		if !inner(d) || own[d] || RootOffline(d) {
			roots = append(roots, d)
		}
	}
	SetLibraryRoots(roots)
	return nil
}

type basedSeries struct {
	Series
	root   string // the library folder its issue ids are relative to
	issues []Issue
}

// seriesRoots finds, for each series, the library folder its ids came from.
// One whose ids don't say is left out.
func (s *Store) seriesRoots() ([]basedSeries, error) {
	all, err := s.ListSeries()
	if err != nil {
		return nil, err
	}
	var out []basedSeries
	for _, sr := range all {
		issues, err := s.ListIssues(sr.ID)
		if err != nil {
			return nil, err
		}
		if root, ok := rootOfIDs(sr.FolderPath, issues); ok {
			out = append(out, basedSeries{sr, root, issues})
		}
	}
	return out, nil
}

// issuePath is the path an issue id holds; ok is false for any other id.
func issuePath(iss Issue) (rel string, ok bool) {
	b, err := base64.RawURLEncoding.DecodeString(iss.ID)
	rel = filepath.FromSlash(string(b))
	return rel, err == nil && filepath.IsLocal(rel) && filepath.Base(rel) == iss.Filename
}

// rootOfIDs works out the folder that a series' issue ids are relative to:
// the one that puts an issue in the series' own folder, else in one inside it
// ("Naruto/Volume 1").
func rootOfIDs(folder string, issues []Issue) (string, bool) {
	folder = filepath.Clean(folder)
	loose := IsLoose(folder)
	folder = DiskFolder(folder)
	fold := strings.ToLower(folder)
	var above []string // the folder and those above it, outermost first
	for d := folder; ; d = filepath.Dir(d) {
		above = append([]string{d}, above...)
		if d == filepath.Dir(d) {
			break
		}
	}
	for _, inside := range []bool{false, true} {
		for _, iss := range issues {
			rel, ok := issuePath(iss)
			if !ok || iss.Root != "" {
				continue
			}
			if filepath.Dir(rel) == "." { // in the library folder itself
				if loose {
					return folder, true
				}
				continue // a loose comic shown in this series
			}
			for _, root := range above {
				dir := strings.ToLower(filepath.Join(root, filepath.Dir(rel)))
				if dir == fold || (inside && within(dir, fold)) {
					return root, true
				}
			}
		}
	}
	return "", false
}

// RebaseSeries gives the series whose library folder changed the ids they have
// now, with everything kept by id: reading places, bookmarks, matches, edits,
// lists. It reads only the database. A series in an offline folder waits.
func (s *Store) RebaseSeries() error {
	based, err := s.seriesRoots()
	if err != nil {
		return err
	}
	type move struct {
		basedSeries
		to string
	}
	var moves []move
	loose := map[string]int{} // folder that isn't a library folder any more -> its loose series
	for _, b := range based {
		to, ok := RootOf(b.FolderPath)
		if !ok || strings.EqualFold(to, b.root) || RootOffline(to) {
			continue
		}
		moves = append(moves, move{b, to})
		if IsLoose(b.FolderPath) && DiskFolder(b.FolderPath) == b.root && inFolderItself(b.issues) {
			loose[b.root]++
		}
	}
	for _, m := range moves {
		id, folder := m.ID, m.FolderPath
		switch {
		case loose[DiskFolder(folder)] == 1 && IsLoose(folder) && inFolderItself(m.issues):
			// The only series in what is a folder of comics now: that one's.
			// Several stay as they are, a folder that mixes series.
			folder = m.root
			id = seriesIDIn(m.to, folder)
		case folder == m.to:
			// The other way round: its comics are loose now, and the scan
			// groups them by name. This row goes on as theirs if that's one series.
			if name, one := oneLooseName(m.issues, filepath.Base(folder)); one {
				id, folder = SlugifyName(name), LooseFolder(m.to, name)
			} else {
				folder = LooseFolder(m.to, filepath.Base(folder))
			}
		default:
			id = seriesIDIn(m.to, folder)
		}
		if err := s.rebase(m.Series, m.issues, m.root, m.to, id, folder); err != nil {
			// Left as it was; the scan says what it can't list.
			log.Printf("store: moving %s from library folder %s to %s: %v", m.ID, m.root, m.to, err)
		}
	}
	return nil
}

// inFolderItself reports whether any of the issues is in the library folder and
// not in a folder inside it.
func inFolderItself(issues []Issue) bool {
	return slices.ContainsFunc(issues, func(i Issue) bool {
		rel, ok := issuePath(i)
		return i.Root == "" && (!ok || filepath.Dir(rel) == ".")
	})
}

func seriesIDIn(root, folder string) string {
	if IsLoose(folder) {
		folder = filepath.Join(DiskFolder(folder), filepath.Base(folder))
	}
	rel, _ := filepath.Rel(root, folder)
	return FolderSeriesID(rel)
}

func oneLooseName(issues []Issue, fallback string) (string, bool) {
	name := ""
	for _, iss := range issues {
		n := LooseSeriesName(iss.Filename, fallback)
		if name != "" && SlugifyName(n) != SlugifyName(name) {
			return "", false
		}
		if name == "" {
			name = n
		}
	}
	return name, name != ""
}

func (s *Store) rebase(sr Series, issues []Issue, from, to, id, folder string) error {
	newPath := func(rel string) (string, bool) {
		r, err := filepath.Rel(to, filepath.Join(from, rel))
		return filepath.ToSlash(r), err == nil && filepath.IsLocal(r)
	}
	if id != sr.ID {
		if err := s.clearRemoved(id); err != nil {
			return err
		}
	}
	var pairs []IDPair
	for _, iss := range issues {
		rel, ok := issuePath(iss)
		if !ok || iss.Root != "" {
			continue
		}
		p, ok := newPath(rel)
		if !ok {
			continue // a twin folder outside the new library folder
		}
		pair := IDPair{Old: iss.ID, New: PathToID(p)}
		if other, err := s.SeriesIDForComic(pair.New); err == nil && other != sr.ID {
			if err := s.clearRemoved(other); err != nil {
				return err
			}
		}
		pairs = append(pairs, pair)
	}
	if err := s.MigrateSeriesFolder(sr.ID, id, folder, sr.Name, pairs); err != nil {
		return err
	}
	if cover, ok := newPath(filepath.FromSlash(sr.CoverPath)); ok && sr.CoverPath != "" {
		if err := s.UpdateSeriesCoverPath(id, cover); err != nil {
			return err
		}
	}
	return s.TouchSeries(id) // devices must hear of the new ids
}

// clearRemoved makes way for a series that gets the id of series id. One of a
// folder that was removed is in the way only until the scan drops it. While a
// folder is offline that can't be told, as its path may be spelled another way
// in the rows (see unseenRoot in the scanner).
func (s *Store) clearRemoved(id string) error {
	other, err := s.GetSeries(id)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, listed := RootOf(other.FolderPath); listed || slices.ContainsFunc(LibraryRoots(), RootOffline) {
		return fmt.Errorf("%s has the same id %q", other.FolderPath, id)
	}
	return s.RemoveSeries([]string{id}, time.Now())
}

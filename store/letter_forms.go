package store

import (
	"path/filepath"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// An accented letter can be stored as one character (NFC) or as a plain letter
// and an accent (NFD). Older Mac disks turn every name into the second, others
// keep what they get, and a copy or a network share can change it. The names
// look the same, but ids are made from the bytes, so a scan would take every
// comic with an accent in its path for a new one. This file moves the rows to
// the ids the names on disk give, as is done for capitals.

// FoldName is a name or path as compared where neither capitals nor the way
// accents are stored count.
func FoldName(name string) string { return strings.ToLower(norm.NFC.String(name)) }

// sameButForm reports whether two paths differ, in how accents are stored.
func sameButForm(a, b string) bool {
	return FoldName(a) == FoldName(b) && !strings.EqualFold(a, b)
}

// DiskPaths is what a scan found, as paths below the library folders.
type DiskPaths struct {
	Comics  []string
	Folders []string // of the series
}

// AdoptLetterForms gives the comics and series folders whose accents the disk
// stores another way now the spelling it has, with everything kept by id. leave
// says a series can't be changed in this scan. It returns the old ids of
// comics that changed.
func (s *Store) AdoptLetterForms(disk DiskPaths, leave func(*Series) bool) ([]string, error) {
	there := map[string]bool{} // comic ids
	comics := map[string]string{}
	for _, rel := range disk.Comics {
		rel = filepath.ToSlash(rel) // as in the ids
		if !isASCII(rel) {
			there[PathToID(rel)] = true
			comics[FoldName(rel)] = rel
		}
	}
	if len(comics) == 0 {
		return nil, nil
	}
	folders := map[string]string{}
	onDisk := map[string]bool{}
	for _, rel := range disk.Folders {
		// A series can have only volume folders: the ones above count too.
		for ; rel != "." && rel != string(filepath.Separator); rel = filepath.Dir(rel) {
			if !isASCII(rel) {
				onDisk[rel] = true
				folders[FoldName(rel)] = rel
			}
		}
	}

	all, err := s.ListSeries()
	if err != nil {
		return nil, err
	}
	files, err := s.ListIssueFiles()
	if err != nil {
		return nil, err
	}
	stored := map[string]bool{}
	for _, list := range files {
		for _, f := range list {
			stored[f.ID] = true
		}
	}
	byFolder := map[string]bool{}
	for i := range all {
		byFolder[all[i].FolderPath] = true
	}

	var old []string
	for i := range all {
		sr := &all[i]
		var pairs []IDPair
		issues := make([]Issue, len(files[sr.ID]))
		accents := !isASCII(sr.FolderPath)
		for i, f := range files[sr.ID] {
			issues[i] = Issue{ID: f.ID, Filename: f.Filename, Root: f.Root}
			was := idPath(f.ID)
			if isASCII(was) {
				continue
			}
			accents = true
			now, ok := comics[FoldName(was)]
			if there[f.ID] || !ok || !sameButForm(was, now) || stored[PathToID(now)] {
				continue
			}
			pairs = append(pairs, IDPair{Old: f.ID, New: PathToID(now), Filename: filepath.Base(now)})
		}
		if !accents {
			continue
		}
		folder := sr.FolderPath
		if root, ok := rootOfIDs(folder, issues); ok {
			if rel, err := filepath.Rel(root, folder); err == nil && !onDisk[rel] {
				if now, ok := folders[FoldName(rel)]; ok && sameButForm(rel, now) && !byFolder[filepath.Join(root, now)] {
					folder = filepath.Join(root, now)
				}
			}
		}
		if len(pairs) == 0 && folder == sr.FolderPath || leave(sr) {
			continue
		}
		if err := s.MigrateSeriesFolder(sr.ID, sr.ID, folder, NameAfterRename(sr, filepath.Base(folder)), pairs); err != nil {
			return old, err
		}
		if cover, ok := comics[FoldName(sr.CoverPath)]; ok {
			if err := s.UpdateSeriesCoverPath(sr.ID, cover); err != nil {
				return old, err
			}
		}
		// Devices must hear of the new ids.
		if err := s.TouchSeries(sr.ID); err != nil {
			return old, err
		}
		byFolder[folder] = true
		for _, p := range pairs {
			stored[p.New] = true
			old = append(old, p.Old)
		}
	}
	return old, nil
}

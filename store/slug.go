package store

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var (
	nonAlphanumeric = regexp.MustCompile(`[^a-z0-9]+`)
	// The same in every script: what is left when only spaces and punctuation go.
	nonWord = regexp.MustCompile(`[^\p{L}\p{M}\p{N}]+`)
)

// SlugifyName derives a series ID from a folder name. Moved from the scanner
// so non-server packages (organize) produce identical IDs; do not change the
// algorithm: every series_id in existing databases came from it.
//
// The first change since: a name whose letters the slug loses (Japanese, Chinese,
// Korean, Cyrillic...) also gets a short hash of the whole name. "ナルト (2002)"
// and "ワンピース (2002)" were both "2002", one series. A row that has the old
// id keeps it: see OldSeriesIDs.
//
// Since then, "é" counts as one letter however the disk stores it (NFC, or NFD
// on Mac disks from before 2017), so a series keeps its id on another disk.
func SlugifyName(name string) string {
	return slugAsStored(norm.NFC.String(name))
}

// slugAsStored is SlugifyName without a care for how accents are stored.
func slugAsStored(name string) string {
	s := asciiSlug(name)
	key := lostLettersKey(name, s)
	if key == "" && s != "" {
		return s
	}
	if key == "" { // "!!!"
		if key = norm.NFC.String(strings.TrimSpace(name)); key == "" {
			return ""
		}
	}
	sum := sha256.Sum256([]byte(key))
	return strings.TrimPrefix(s+"-"+hex.EncodeToString(sum[:5]), "-")
}

// asciiSlug is the slug without the hash: every id until December 2026.
func asciiSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonAlphanumeric.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	return s
}

// lostLettersKey is the name in lower case with only its words, when its slug
// says too little: the name has letters of a script other than Latin, or has
// only accented ones ("É (2002)"). Else "", so "Astérix" stays "ast-rix".
// Spaces and punctuation don't count, as in a slug, nor does whether a disk
// stores "が" as one character or two.
func lostLettersKey(name, slug string) string {
	latin := strings.ContainsAny(slug, "abcdefghijklmnopqrstuvwxyz")
	for _, r := range name {
		if r > unicode.MaxASCII && unicode.IsLetter(r) && !(latin && unicode.Is(unicode.Latin, r)) {
			s := strings.ToLower(norm.NFC.String(name))
			return strings.Trim(nonWord.ReplaceAllString(s, "-"), "-")
		}
	}
	return ""
}

// FolderSeriesID is the id of a series folder, rel being its path below the
// library folder: the slug of its name directly under it, else the slugs of
// every folder on the way joined by "--", which no plain slug contains.
func FolderSeriesID(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, p := range parts {
		parts[i] = SlugifyName(p)
	}
	return strings.Join(parts, "--")
}

func hasEmptyPart(id string) bool { return slices.Contains(strings.Split(id, "--"), "") }

// UnnamedSeries is a row whose id has an empty part ("", "manga--"): no
// request can name it, so it must get the id its folder has now.
type UnnamedSeries struct{ OldID, NewID, Folder, Name string }

// KeptIDs are the series ids that aren't the ones their folders would get today.
// The rows keep them, so nothing a device or the database holds by series is lost.
type KeptIDs struct {
	ByID map[string]string // the id a folder gets today -> the one its row has
	// ByFolder has the rows that share today's id with another row: the folder
	// "Astérix" twice, with its accent stored in two ways, was two series.
	ByFolder map[string]string // series.folder_path -> id
	// Unnamed rows have an old id that nothing can use.
	Unnamed []UnnamedSeries
}

// madeFrom reports whether an older version could have given a folder this id:
// one before names in other scripts had a hash, or one that took "é" stored as
// two characters for another letter than "é" stored as one.
func madeFrom(id, rel string) bool {
	ids, folders := strings.Split(id, "--"), strings.Split(filepath.ToSlash(rel), "/")
	if len(ids) != len(folders) {
		return false
	}
	for i, f := range folders {
		if !slices.ContainsFunc([]string{f, norm.NFC.String(f), norm.NFD.String(f)}, func(f string) bool {
			return ids[i] == slugAsStored(f) || ids[i] == asciiSlug(f)
		}) {
			return false
		}
	}
	return true
}

// OldSeriesIDs finds the rows whose id came from an older version.
func (s *Store) OldSeriesIDs() (KeptIDs, error) {
	kept := KeptIDs{ByID: map[string]string{}, ByFolder: map[string]string{}}
	rows, err := s.db.Query(`SELECT id, name, folder_path FROM series ORDER BY id`)
	if err != nil {
		return kept, err
	}
	defer rows.Close()
	type row struct{ id, now, name, folder string }
	var old []row
	have := map[string]bool{}
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.name, &r.folder); err != nil {
			return kept, err
		}
		have[r.id] = true
		if isASCII(r.folder) && !hasEmptyPart(r.id) {
			continue // its id never changed
		}
		old = append(old, r)
	}
	if err := rows.Err(); err != nil {
		return kept, err
	}
	for listed := range 2 { // those in a library folder first
		for _, r := range old {
			root, ok := RootOf(r.folder)
			if ok != (listed == 0) {
				continue
			}
			if !ok { // the library is on another disk now
				if root, ok, err = s.oldRoot(r.id, r.folder); err != nil {
					return kept, err
				} else if !ok {
					continue
				}
			}
			folder := r.folder
			if IsLoose(folder) {
				folder = filepath.Join(DiskFolder(folder), filepath.Base(folder))
			}
			rel, err := filepath.Rel(root, folder)
			if err != nil || rel == "." {
				continue
			}
			now := FolderSeriesID(rel)
			if now == r.id || !madeFrom(r.id, rel) {
				continue
			}
			switch {
			case hasEmptyPart(r.id):
				kept.Unnamed = append(kept.Unnamed, UnnamedSeries{OldID: r.id, NewID: now, Folder: r.folder, Name: r.name})
			case have[now] || kept.ByID[now] != "":
				kept.ByFolder[r.folder] = r.id
			default:
				kept.ByID[now] = r.id
			}
		}
	}
	return kept, nil
}

// oldRoot is the library folder that a series' comic ids came from.
func (s *Store) oldRoot(seriesID, folder string) (string, bool, error) {
	issues, err := s.ListIssues(seriesID)
	if err != nil {
		return "", false, err
	}
	root, ok := rootOfIDs(folder, issues)
	return root, ok, nil
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII })
}

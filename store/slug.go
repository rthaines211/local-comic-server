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
// The one change since: a name whose letters the slug loses (Japanese, Chinese,
// Korean, Cyrillic...) also gets a short hash of the whole name. "ナルト (2002)"
// and "ワンピース (2002)" were both "2002", one series. A row that has the old
// id keeps it: see OldSeriesIDs.
func SlugifyName(name string) string {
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
func FolderSeriesID(rel string) string { return folderID(rel, SlugifyName) }

func folderID(rel string, slug func(string) string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, p := range parts {
		parts[i] = slug(p)
	}
	return strings.Join(parts, "--")
}

// UnnamedSeries is a row whose id has an empty part ("", "manga--"): no
// request can name it, so it must get the id its folder has now.
type UnnamedSeries struct{ OldID, NewID, Folder, Name string }

// OldSeriesIDs maps the id a folder gets today to the one its row was given
// before names in other scripts had a hash, for the rows that still have it.
// They keep it, so nothing a device or the database holds by series is lost.
// Rows whose old id is unusable are in unnamed instead.
func (s *Store) OldSeriesIDs() (old map[string]string, unnamed []UnnamedSeries, err error) {
	rows, err := s.db.Query(`SELECT id, name, folder_path FROM series`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	old = map[string]string{}
	for rows.Next() {
		var id, name, folder string
		if err := rows.Scan(&id, &name, &folder); err != nil {
			return nil, nil, err
		}
		root, ok := RootOf(folder)
		if !ok || IsLoose(folder) {
			continue
		}
		rel, err := filepath.Rel(root, folder)
		if err != nil || rel == "." {
			continue
		}
		now := FolderSeriesID(rel)
		if now == id || id != folderID(rel, asciiSlug) {
			continue
		}
		if slices.Contains(strings.Split(id, "--"), "") {
			unnamed = append(unnamed, UnnamedSeries{OldID: id, NewID: now, Folder: folder, Name: name})
		} else {
			old[now] = id
		}
	}
	return old, unnamed, rows.Err()
}

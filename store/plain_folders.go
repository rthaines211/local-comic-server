package store

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Some folders are named after what is in them and not after a series:
// "Batman/TPB", "Batman/Issues", "Batman/2016". The folder above says which
// series it is.
var (
	yearFolderRe    = regexp.MustCompile(`^[(\[]?((?:19|20)\d{2})[)\]]?$`)
	singlesFolderRe = regexp.MustCompile(`(?i)^(?:(?:single[\s_-]*)?issues|singles|floppies|digital|scans|comics|cb[rz7])$`)
	bookFolderRes   = []struct {
		re          *regexp.Regexp
		tag, format string
	}{
		{regexp.MustCompile(`(?i)^(?:tpbs?|trades?|trade[\s_-]*paperbacks?|collected(?:[\s_-]*editions?)?|collections?)$`), "TPB", "tpb"},
		{regexp.MustCompile(`(?i)^(?:hcs?|hard[\s_-]*covers?|deluxe(?:[\s_-]*editions?)?)$`), "HC", "hc"},
		{regexp.MustCompile(`(?i)^omnibus(?:es)?$`), "Omnibus", "omnibus"},
	}
)

// PlainFolder reports whether a folder's name says nothing of the series in it.
func PlainFolder(name string) bool {
	return yearFolderRe.MatchString(name) || SinglesFolder(name) || BookFormat(name) != ""
}

// SinglesFolder reports whether a folder is named like one of single issues.
func SinglesFolder(name string) bool { return singlesFolderRe.MatchString(name) }

// BookFormat is the format (issues.format) of what is in a folder of collected
// editions, from its path or name, and "" for any other.
func BookFormat(folder string) string {
	name := filepath.Base(folder)
	for _, b := range bookFolderRes {
		if b.re.MatchString(name) {
			return b.format
		}
	}
	return ""
}

// FolderTitle is what a folder says the series in it is called: its name, but
// "Batman (TPB)" for "Batman/TPB", "Batman (2016)" for "Batman/2016", and
// "Batman" for "Batman/Issues". Directly in a library folder nothing above it
// says more.
func FolderTitle(folder string) string {
	name := filepath.Base(folder)
	if IsLoose(folder) || !PlainFolder(name) {
		return name
	}
	above := filepath.Dir(filepath.Clean(folder))
	if root, ok := RootOf(folder); !ok || root == above || root == filepath.Clean(folder) {
		return name
	}
	title := SeriesName(FolderTitle(above))
	if m := yearFolderRe.FindStringSubmatch(name); m != nil {
		return title + " (" + m[1] + ")"
	}
	for _, b := range bookFolderRes {
		if b.re.MatchString(name) {
			return title + " (" + b.tag + ")"
		}
	}
	return title
}

// SeriesFolderName is the name to read a series' title from: its folder's, or
// the one it is shown with when the folder says nothing.
func SeriesFolderName(s *Series) string {
	if s.FolderPath == "" {
		return s.Name
	}
	if name := filepath.Base(s.FolderPath); IsLoose(s.FolderPath) || !PlainFolder(name) {
		return name
	}
	return s.Name
}

// NamePlainFolder gives a series listed as "TPB" the name and year its folder
// has now (FolderTitle), unless someone typed another. changed says it did.
func (s *Store) NamePlainFolder(sr *Series, title string, year int) (changed bool, err error) {
	base := filepath.Base(sr.FolderPath)
	name := SeriesName(title)
	if title == base || name == sr.Name || sr.Name != base && sr.Name != SeriesName(base) {
		return false, nil
	}
	res, err := s.db.Exec(`UPDATE series SET name = ?1, year = CASE WHEN COALESCE(year, 0) = 0 THEN ?2 ELSE year END,
		updated_at = CURRENT_TIMESTAMP WHERE id = ?3 AND name_typed = 0`, name, year, sr.ID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetBookFormat marks a series' comics as collected editions, where nothing
// says what they are.
func (s *Store) SetBookFormat(seriesID, format string) error {
	res, err := s.db.Exec(`UPDATE issues SET format = ? WHERE series_id = ? AND COALESCE(format, '') = '' AND `+notTyped("format"), format, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return s.TouchSeries(seriesID)
	}
	return nil
}

// withoutBookTag takes the "(TPB)" that FolderTitle added off a name.
func withoutBookTag(folder, name string) string {
	for _, b := range bookFolderRes {
		if b.re.MatchString(filepath.Base(folder)) {
			return strings.TrimSpace(strings.TrimSuffix(name, "("+b.tag+")"))
		}
	}
	return name
}

package store

import (
	"database/sql"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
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
	if name := filepath.Base(s.FolderPath); IsLoose(s.FolderPath) || !PlainFolder(name) && !vagueFolderRe.MatchString(name) {
		return name
	}
	return s.Name
}

// MatchFolder is what to look a series up by in a matching data file: the name and
// the year someone typed, or else what its folder says.
func (s *Store) MatchFolder(sr *Series) (parse.Folder, error) {
	folder := parse.ParseFolder(SeriesFolderName(sr))
	if NameTyped(sr) {
		if typed := parse.ParseFolder(sr.Name); len(parse.Words(typed.Series)) > 0 {
			folder.Series = typed.Series
			if typed.Year != 0 {
				folder.Year = typed.Year
			}
		}
	}
	typed, err := s.YearTyped(sr.ID)
	if err == nil && typed && sr.Year > 0 {
		folder.Year = sr.Year
	}
	return folder, err
}

// vagueFolderRe is a folder where comics lie until someone sorts them.
var vagueFolderRe = regexp.MustCompile(`(?i)^(?:(?:my[\s_-]*)?(?:new|unsorted|unread|unknown|misc(?:ellaneous)?|various|other|temp|tmp|inbox|incoming|imports?|imported|downloads?|downloaded|to[\s_-]*(?:read|sort|do)|desktop|documents|torrents|stuff)` +
	`(?:[\s_-]*(?:comics?|issues?|releases?|arrivals|files|folder|stuff))?|untitled[\s_-]*folder|(?:my|all|some|more|old)[\s_-]*comics?)(?:[\s_-]*\(?\d{1,3}\)?)?$`)

// saysLittle is whether neither a folder's name nor the one above it tells which
// series is in it.
func saysLittle(folder string) bool {
	name := filepath.Base(folder)
	return folder != "" && !IsLoose(folder) && (vagueFolderRe.MatchString(name) || PlainFolder(name) && FolderTitle(folder) == name)
}

// NameFromFiles gives sr, for looking it up, the name that its comics have for
// their series when its folder says little ("Downloads"). They have to agree, and
// half of them to say it. It saves nothing: tomorrow other comics can lie there.
func (s *Store) NameFromFiles(sr *Series) error {
	if !saysLittle(sr.FolderPath) || NameTyped(sr) || sr.FolderName != "" {
		return nil
	}
	rows, err := s.db.Query(`SELECT COALESCE(f.series, '') FROM issues i LEFT JOIN issue_file_dates f ON f.issue_id = i.id WHERE i.series_id = ? ORDER BY i.position`, sr.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	all, say, name := 0, 0, ""
	for rows.Next() {
		var is string
		if err := rows.Scan(&is); err != nil {
			return err
		}
		all++
		if is == "" {
			continue
		}
		if say++; name == "" {
			name = is
		} else if parse.CanonicalKey(name) != parse.CanonicalKey(is) {
			return rows.Err()
		}
	}
	if err := rows.Err(); err != nil || name == "" || say*2 < all {
		return err
	}
	sr.Name = name
	return nil
}

// rereadVagueFolders has the comics in such folders read once more, for the name
// that wasn't noted before.
func rereadVagueFolders(db *sql.DB) error {
	rows, err := db.Query(`SELECT id, folder_path FROM series`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id, folder string
		if err := rows.Scan(&id, &folder); err != nil {
			return err
		}
		if vagueFolderRe.MatchString(filepath.Base(folder)) || PlainFolder(filepath.Base(folder)) {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, id := range ids {
		if _, err := db.Exec(`UPDATE issue_file_dates SET size = -1 WHERE issue_id IN (SELECT id FROM issues WHERE series_id = ?)`, id); err != nil {
			return err
		}
	}
	return nil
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

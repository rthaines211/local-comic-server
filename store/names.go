package store

import (
	"database/sql"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
)

var (
	nameGroupRe = regexp.MustCompile(`\s*(?:\(([^()]*)\)|\[([^\[\]]*)\])`)
	nameYearRe  = regexp.MustCompile(`^\s*(?:19|20)\d{2}(?:\s*[-–]\s*(?:(?:19|20)\d{2}|present)?)?\s*$`)
	// How a download was made. After one of these every group is the
	// downloader's: "(2012) (Digital) (Zone Empire)".
	nameTagRe = regexp.MustCompile(`(?i)^\s*(?:(?:hybrid[\s-]*)?(?:digital|webrip|web-?dl|c2c)(?:[\s-].*)?|web|hd|hq|\d{3,4}px|\d{3,4}p|scans?|retail|complete|fixed|cb[rz7t]|pdf|epub)\s*$`)
	// Which issues are in it: "(001-054)", "(#1-6)", "(v01-v09 + TPB)".
	nameRangeRe = regexp.MustCompile(`(?i)^\s*(?:#|v|vol\.?\s*|issues?\s*)?\d{1,4}\s*[-–]\s*(?:#|v|vol\.?\s*)?\d{1,4}(?:\s*[+,&].*)?\s*$`)
	// Who made it. Only after a year: before it, or without one, it could be
	// part of a title.
	nameGroupsRe = regexp.MustCompile(`(?i)(?:^|[\s-])(?:empire|dcp|minutemen|novus|shadowcat|oroboros|bchry|glorith|kileko|danke|lucaz|1r0n|nahga)\s*$`)
)

// SeriesName is what a series is called when nobody typed a name: its folder's
// name without what a download leaves in it, "Saga (2012)" for
// "Saga_(2012)_(Digital)_(Zone-Empire)". Other brackets stay, because they can
// be part of the title: "Batman (New 52)".
func SeriesName(folder string) string {
	name := strings.ReplaceAll(folder, "_", " ")
	var out strings.Builder
	at, year, tagged := 0, false, false
	for _, m := range nameGroupRe.FindAllStringSubmatchIndex(name, -1) {
		out.WriteString(name[at:m[0]])
		at = m[1]
		in := ""
		if m[2] >= 0 {
			in = name[m[2]:m[3]]
		} else {
			in = name[m[4]:m[5]]
		}
		switch {
		case nameYearRe.MatchString(in) && !(tagged && year):
			year = true
			out.WriteString(name[m[0]:m[1]])
		case tagged:
		case nameTagRe.MatchString(in):
			tagged = true
		case nameRangeRe.MatchString(in), year && nameGroupsRe.MatchString(in):
		default:
			out.WriteString(name[m[0]:m[1]])
		}
	}
	out.WriteString(name[at:])
	clean := strings.Trim(strings.Join(strings.Fields(out.String()), " "), " -")
	if len(parse.Words(parse.ParseFolder(clean).Series)) == 0 {
		return folder
	}
	return clean
}

// NameTyped reports whether someone typed the series' name: it isn't what the
// folder gives, now or in versions before SeriesName, or its series.json.
func NameTyped(s *Series) bool {
	base := filepath.Base(s.FolderPath)
	return s.Name != base && s.Name != SeriesName(base) && s.Name != SeriesName(FolderTitle(s.FolderPath)) &&
		(s.Name != s.FolderName || s.FolderName == "")
}

// NameAfterRename is what a series is called once its folder has the name
// folder: from that, or the name someone typed in or its series.json gives,
// which have nothing to do with it.
func NameAfterRename(s *Series, folder string) string {
	if NameTyped(s) || s.FolderName != "" && s.Name == s.FolderName {
		return s.Name
	}
	return SeriesName(folder)
}

// tidyLibrary gives series listed before SeriesName was there the name and the
// year their folder has, and collected editions listed as "01" their number as
// all others have it. Only what nobody typed changes, and only once: see
// migrate.
func tidyLibrary(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tidySeriesTx(tx, ""); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT i.id, i.series_id, i.filename, i.number FROM issues i LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		WHERE i.number GLOB '0[0-9]*' AND COALESCE(e.manual_fields, '') NOT LIKE '%"number"%'`)
	if err != nil {
		return err
	}
	type padded struct{ id, series, number string }
	var fix []padded
	for rows.Next() {
		var p padded
		var filename string
		if err := rows.Scan(&p.id, &p.series, &filename, &p.number); err != nil {
			rows.Close()
			return err
		}
		if f := parse.ParseFile(filename); f.IsCollection && f.Number == p.number {
			fix = append(fix, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range fix {
		if _, err := tx.Exec(`UPDATE issues SET number = ? WHERE id = ?`, parse.TrimNumber(p.number), p.id); err != nil {
			return err
		}
		if err := touchTx(tx, p.series); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// tidySeriesTx does it for one series, or for all with id "".
func tidySeriesTx(tx *sql.Tx, id string) error {
	rows, err := tx.Query(`SELECT id, name, folder_path, COALESCE(year, 0) FROM series WHERE ?1 = '' OR id = ?1`, id)
	if err != nil {
		return err
	}
	var all []Series
	for rows.Next() {
		var s Series
		if err := rows.Scan(&s.ID, &s.Name, &s.FolderPath, &s.Year); err != nil {
			rows.Close()
			return err
		}
		all = append(all, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, s := range all {
		base := filepath.Base(s.FolderPath)
		name, year := s.Name, s.Year
		if name == base {
			name = SeriesName(base)
		}
		if year == 0 {
			year = parse.ParseFolder(base).Year
		}
		if name == s.Name && year == s.Year {
			continue
		}
		if _, err := tx.Exec(`UPDATE series SET name = ?, year = ? WHERE id = ?`, name, year, s.ID); err != nil {
			return err
		}
		if err := touchTx(tx, s.ID); err != nil {
			return err
		}
	}
	return nil
}

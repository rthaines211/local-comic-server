package store

import (
	"database/sql"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
)

var fractionRe = regexp.MustCompile(`^\d+\.(\d+)$`)

// misread reports whether an older version took number from a date or a year in
// the file's name: 1.2012 from "Saga.001.2012.Digital", 7.06 from
// "Batman 25 07.06.2017".
func misread(number, filename string) bool {
	m := fractionRe.FindStringSubmatch(number)
	if m == nil {
		return false
	}
	if len(m[1]) == 4 && (m[1][:2] == "19" || m[1][:2] == "20") {
		return true
	}
	re := regexp.MustCompile(`(?:^|\D)0*` + regexp.QuoteMeta(number) + `\.(?:19|20)\d{2}(?:\D|$)`)
	return re.MatchString(filename)
}

// rereadNumbers gives comics whose names weren't understood before (see
// parse.Plain) their number, once: where there is none, or one that is part of
// a date. Any other stays, and so does what someone typed.
func rereadNumbers(db *sql.DB) error {
	return reread(db, func(number, filename, title string) bool {
		return (number == "" || misread(number, filename)) && parse.Reworded(filename)
	})
}

// rereadUnusualNumbers does the same for numbers that were read in part, 1 for
// "1A" and "-1" (parse.ReadInPart). It has the comics' own details read again,
// which now go before a name, and sorts what was typed as such a number.
func rereadUnusualNumbers(db *sql.DB) error {
	if err := reread(db, parse.ReadInPart); err != nil {
		return err
	}
	_, err := db.Exec(`UPDATE issue_file_dates SET size = -1 WHERE number = ''`)
	return err
}

// rereadVolumeIssues does it for comics that were taken for books: "Batman Vol. 3
// Issue 12" had the number 3 and the format of a collected edition.
func rereadVolumeIssues(db *sql.DB) error {
	if err := reread(db, func(number, filename, _ string) bool {
		volume, was := parse.WasTakenForBook(filename)
		return was && number == volume
	}); err != nil {
		return err
	}
	rows, err := db.Query(`SELECT i.id, i.filename FROM issues i LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		WHERE i.format = 'tpb' AND COALESCE(e.manual_fields, '') NOT LIKE '%"format"%'`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id, filename string
		if err := rows.Scan(&id, &filename); err != nil {
			rows.Close()
			return err
		}
		if _, was := parse.WasTakenForBook(filename); was {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := db.Exec(`UPDATE issues SET format = '' WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// reread gives the comics whose number wrong picks the one in their name now.
func reread(db *sql.DB, wrong func(number, filename, title string) bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT i.id, i.filename, i.number, i.series_id, s.folder_path, COALESCE(e.manual_fields, '') LIKE '%"number"%'
		FROM issues i JOIN series s ON s.id = i.series_id LEFT JOIN issue_enrichment e ON e.issue_id = i.id`)
	if err != nil {
		return err
	}
	bare := map[string]int{}
	folders := map[string]string{}
	changed := map[string]bool{}
	var todo []Issue
	for rows.Next() {
		var i Issue
		var folder string
		var typed bool
		if err := rows.Scan(&i.ID, &i.Filename, &i.Number, &i.SeriesID, &folder, &typed); err != nil {
			rows.Close()
			return err
		}
		if parse.BareNumber(i.Filename) {
			bare[i.SeriesID]++
		}
		folders[i.SeriesID] = folder
		if !typed {
			todo = append(todo, i)
		} else if strings.HasPrefix(i.Number, "-") || strings.Contains(i.Number, "½") {
			changed[i.SeriesID] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, i := range todo {
		if noNumberFolderRe.MatchString(issueRelDir(i)) {
			continue
		}
		title := filepath.Base(folders[i.SeriesID])
		if bare[i.SeriesID] > 1 {
			title = ""
		}
		if !wrong(i.Number, i.Filename, title) {
			continue
		}
		n, _ := parse.IssueNumber(i.Filename, title)
		if n == i.Number {
			continue
		}
		if _, err := tx.Exec(`UPDATE issues SET number = ? WHERE id = ?`, n, i.ID); err != nil {
			return err
		}
		changed[i.SeriesID] = true
	}
	for id := range changed {
		if _, err := reorderTx(tx, id); err != nil {
			return err
		}
		if err := touchTx(tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// looseIn reports whether s is a series of comics that lie in dir, or in
// folders of one issue each there, by its made-up folder.
func (s *Series) looseIn(dir string) bool {
	return IsLoose(s.FolderPath) && strings.EqualFold(DiskFolder(s.FolderPath), filepath.Clean(dir))
}

// LooseSeriesOf is the loose series in dir that lists a comic, nil for none. A
// comic stays in it, also when its name is read better than it was.
func (s *Store) LooseSeriesOf(comicID, dir string) *Series {
	id, err := s.SeriesIDForComic(comicID)
	if err != nil {
		return nil
	}
	if sr, err := s.GetSeries(id); err == nil && sr.looseIn(dir) {
		return sr
	}
	return nil
}

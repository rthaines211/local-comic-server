package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
)

// What someone typed can be handed back: then the match says it again, and what
// the match says nothing about, the comic files do.

// SeriesFields and IssueFields are the details that can be handed back, as the
// app calls them.
var (
	SeriesFields = []string{"description", "publisher", "year", "writer", "penciller", "genres"}
	IssueFields  = append([]string{"title", "summary", "number", "format", "cover_date"}, PeopleFields...)
)

func column(field string) string {
	if field == "year" {
		return "start_year"
	}
	return field
}

// TypedFields lists which of a series' details someone typed, and which of its
// comics', by comic id.
func (s *Store) TypedFields(seriesID string) (series []string, issues map[string][]string, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	typed, err := typedInTx(tx, seriesID)
	if err != nil {
		return nil, nil, err
	}
	series, issues = []string{}, map[string][]string{}
	for _, f := range SeriesFields {
		if typed(column(f)) {
			series = append(series, f)
		}
	}
	rows, err := tx.Query(`SELECT issue_id, manual_fields FROM issue_enrichment
		WHERE manual_fields NOT IN ('', '[]') AND issue_id IN (SELECT id FROM issues WHERE series_id = ?)`, seriesID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, nil, err
		}
		var set []string
		_ = json.Unmarshal([]byte(raw), &set)
		for _, f := range IssueFields {
			if slices.Contains(set, f) {
				issues[id] = append(issues[id], f)
			}
		}
	}
	return series, issues, rows.Err()
}

// UntypeSeries empties the details in fields that someone typed about a series,
// and forgets that they did. The ones nobody typed stay. The comics' own details
// are to be read again after it, and the match's applied.
func (s *Store) UntypeSeries(seriesID string, fields []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := noteTypedAt(tx, seriesID, 0, fields); err != nil {
		return err
	}
	typed, err := typedInTx(tx, seriesID)
	if err != nil {
		return err
	}
	var creators string
	if err := tx.QueryRow(`SELECT creators FROM series_enrichment WHERE series_id = ?`, seriesID).Scan(&creators); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	var credits []Creator
	_ = json.Unmarshal([]byte(creators), &credits)
	left := []string{}
	for _, f := range SeriesFields {
		if !typed(column(f)) {
			continue
		}
		if !slices.Contains(fields, f) {
			left = append(left, column(f))
			continue
		}
		var stmt string
		switch f {
		case "description":
			stmt = `UPDATE series_enrichment SET description = '' WHERE series_id = ?`
		case "publisher", "year":
			blank := map[string]string{"publisher": `''`, "year": `0`}[f]
			if _, err := tx.Exec(`UPDATE series SET `+f+` = `+blank+` WHERE id = ?`, seriesID); err != nil {
				return err
			}
			stmt = `UPDATE series_enrichment SET ` + column(f) + ` = ` + blank + ` WHERE series_id = ?`
		case "writer", "penciller":
			is := map[string]func(string) bool{"writer": WriterJob, "penciller": PencillerJob}[f]
			credits = keepJobs(credits, func(job string) bool { return !is(job) })
			stmt = `UPDATE series SET ` + f + ` = '' WHERE id = ?`
		case "genres":
			stmt = `DELETE FROM series_genres WHERE series_id = ?`
		}
		if _, err := tx.Exec(stmt, seriesID); err != nil {
			return err
		}
	}
	noted, err := json.Marshal(left)
	if err != nil {
		return err
	}
	list, err := json.Marshal(append([]Creator{}, credits...))
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE series_enrichment SET manual_fields = ?, creators = ? WHERE series_id = ?`, string(noted), string(list), seriesID); err != nil {
		return err
	}
	// A "manual" row with nothing noted would count as all typed.
	if _, err := tx.Exec(`DELETE FROM series_enrichment WHERE series_id = ? AND status = 'manual' AND manual_fields = '[]'`, seriesID); err != nil {
		return err
	}
	if err := rereadTx(tx, seriesID); err != nil {
		return err
	}
	return tx.Commit()
}

// rereadTx has a series' comics read again for what they say about themselves.
func rereadTx(tx *sql.Tx, seriesID string) error {
	_, err := tx.Exec(`UPDATE issue_file_dates SET size = -1 WHERE issue_id IN (SELECT id FROM issues WHERE series_id = ?)`, seriesID)
	return err
}

// UntypeIssue is UntypeSeries for a comic. Its number and format are what its
// file says right away.
func (s *Store) UntypeIssue(issueID string, fields []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := noteTypedAt(tx, issueID, 0, fields); err != nil {
		return err
	}
	var raw, seriesID, folder, filename string
	err = tx.QueryRow(`SELECT e.manual_fields, i.series_id, s.folder_path, i.filename FROM issue_enrichment e
		JOIN issues i ON i.id = e.issue_id JOIN series s ON s.id = i.series_id WHERE e.issue_id = ?`, issueID).
		Scan(&raw, &seriesID, &folder, &filename)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var set []string
	_ = json.Unmarshal([]byte(raw), &set)
	back := map[string]bool{}
	set = slices.DeleteFunc(set, func(f string) bool {
		back[f] = slices.Contains(IssueFields, f) && slices.Contains(fields, f)
		return back[f]
	})
	noted, err := json.Marshal(append([]string{}, set...))
	if err != nil {
		return err
	}
	blank := []string{"manual_fields = ?"}
	for _, f := range []string{"title", "summary", "cover_date"} {
		if back[f] {
			blank = append(blank, f+" = ''")
		}
	}
	if _, err := tx.Exec(`UPDATE issue_enrichment SET `+strings.Join(blank, ", ")+` WHERE issue_id = ?`, string(noted), issueID); err != nil {
		return err
	}
	if err := untypePeopleTx(tx, issueID, back); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM issue_enrichment WHERE issue_id = ? AND comicvine_issue_id = 0 AND manual_fields = '[]' AND title = '' AND summary = '' AND cover_date = ''`, issueID); err != nil {
		return err
	}
	if back["format"] {
		if _, err := tx.Exec(`UPDATE issues SET format = ? WHERE id = ?`, BookFormat(folder), issueID); err != nil {
			return err
		}
	}
	if back["number"] {
		names, err := filenamesTx(tx, seriesID)
		if err != nil {
			return err
		}
		number := parse.ReadNumber(filename, parse.SeriesTitle(FolderTitle(folder), names)).Value
		if _, err := tx.Exec(`UPDATE issues SET number = ? WHERE id = ?`, number, issueID); err != nil {
			return err
		}
		if _, err := takeNumbersTx(tx, seriesID, nil); err != nil {
			return err
		}
		if _, err := reorderTx(tx, seriesID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func filenamesTx(tx *sql.Tx, seriesID string) ([]string, error) {
	rows, err := tx.Query(`SELECT filename FROM issues WHERE series_id = ?`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

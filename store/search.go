package store

import (
	"slices"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
)

// IssueHit is one issue search result.
type IssueHit struct {
	ID         string `json:"id"`
	SeriesID   string `json:"series_id"`
	SeriesName string `json:"series_name"`
	Number     string `json:"number"`
	Filename   string `json:"filename"`
	Title      string `json:"title"`
}

// SearchIssues returns issues where every word of q appears in the series
// name, number, filename or title, ignoring capitals and accents. SQLite knows
// only plain letters, so the words are compared here.
func (s *Store) SearchIssues(q string, limit int) ([]IssueHit, error) {
	words := strings.Fields(parse.Fold(q))
	if len(words) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT i.id, i.series_id, se.name, i.number, i.filename, ` + issueTitle + `
		FROM issues i JOIN series se ON se.id = i.series_id
		LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		LEFT JOIN issue_file_dates f ON f.issue_id = i.id
		WHERE i.series_id NOT IN ` + hiddenSeries + `
		ORDER BY se.name, i.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IssueHit
	for len(out) < limit && rows.Next() {
		var h IssueHit
		if err := rows.Scan(&h.ID, &h.SeriesID, &h.SeriesName, &h.Number, &h.Filename, &h.Title); err != nil {
			return nil, err
		}
		hay := parse.Fold(h.SeriesName + " " + h.Number + " " + h.Filename + " " + h.Title)
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(hay, w) }) {
			out = append(out, h)
		}
	}
	return out, rows.Err()
}

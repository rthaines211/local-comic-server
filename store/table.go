package store

import (
	"encoding/json"
	"slices"
	"strconv"
)

// TableRow is a comic for the library as a table.
type TableRow struct {
	ComicID, SeriesID, Series, Number, Title, Date, Format, File string

	Writer      string // of the comic itself, "" when only the series has one
	Match       string // of the series, "" for none
	Page, Pages int    // where the reader is, 0 of 0 when not begun
	position    int
}

// ListTable returns every comic that isn't hidden, by series and in reading order.
func (s *Store) ListTable() ([]TableRow, error) {
	rows, err := s.db.Query(`
		SELECT i.id, s.id, s.name, i.number, i.position, COALESCE(i.format, ''), i.filename,
			` + issueTitle + `, ` + issueDate + `, COALESCE(i.writer, ''), COALESCE(e.creators, ''),
			COALESCE(p.current_page, 0), COALESCE(p.total_pages, 0),
			COALESCE(se.volume_name, ''), COALESCE(se.start_year, 0), COALESCE(se.comicvine_volume_id, 0), COALESCE(se.gcd_series_id, 0)
		FROM issues i JOIN series s ON s.id = i.series_id
		LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		LEFT JOIN issue_file_dates f ON f.issue_id = i.id
		LEFT JOIN reading_progress p ON p.comic_id = i.id
		LEFT JOIN series_enrichment se ON se.series_id = s.id
		WHERE s.id NOT IN ` + hiddenSeries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TableRow
	for rows.Next() {
		var r TableRow
		var creators, volume string
		var year, vine, gcd int
		if err := rows.Scan(&r.ComicID, &r.SeriesID, &r.Series, &r.Number, &r.position, &r.Format, &r.File, &r.Title, &r.Date,
			&r.Writer, &creators, &r.Page, &r.Pages, &volume, &year, &vine, &gcd); err != nil {
			return nil, err
		}
		if r.Writer == "" && creators != "" {
			var list []Creator
			_ = json.Unmarshal([]byte(creators), &list)
			r.Writer = namesWith(list, WriterJob)
		}
		r.Writer = PlainNames(r.Writer)
		if vine != 0 || gcd != 0 {
			source, id := "ComicVine", vine
			if vine == 0 {
				source, id = "Grand Comics Database", gcd
			}
			r.Match = source + " " + strconv.Itoa(id)
			if volume != "" {
				if year > 0 {
					volume += " (" + strconv.Itoa(year) + ")"
				}
				r.Match = volume + ", " + r.Match
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// NoNumber is a comic without an issue number.
type NoNumber struct {
	ID       string `json:"id"`
	File     string `json:"file"`
	SeriesID string `json:"series_id"`
	Series   string `json:"series"`
}

// ListWithoutNumber returns the comics that have no number and should: not a
// series' only one, nor books and one-shots.
func (s *Store) ListWithoutNumber() ([]NoNumber, error) {
	rows, err := s.db.Query(`SELECT i.id, i.filename, s.id, s.name FROM issues i JOIN series s ON s.id = i.series_id
		WHERE TRIM(i.number) = '' AND LOWER(COALESCE(i.format, '')) NOT IN ('one-shot', 'tpb', 'hc', 'omnibus')
			AND s.id NOT IN ` + hiddenSeries + `
			AND EXISTS (SELECT 1 FROM issues o WHERE o.series_id = i.series_id AND o.id <> i.id)
		ORDER BY s.name COLLATE NOCASE, i.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NoNumber{}
	for rows.Next() {
		var n NoNumber
		if err := rows.Scan(&n.ID, &n.File, &n.SeriesID, &n.Series); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// SortTable orders rows by before, a comparison of two series, and within a series
// as they are read.
func SortTable(rows []TableRow, before func(a, b *TableRow) int) {
	slices.SortStableFunc(rows, func(a, b TableRow) int {
		if c := before(&a, &b); c != 0 {
			return c
		}
		return a.position - b.position
	})
}

package store

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// SeriesMetadataPatch holds optional edits to a series. Nil fields are not updated.
type SeriesMetadataPatch struct {
	Name, Publisher, Writer, Penciller, Description *string
	Year                                            *int
	Genres                                          *[]string
	At                                              int64 // when it was typed, unix ms; 0 = now
}

// IssueMetadataPatch holds optional edits to an issue. Nil fields are not updated.
type IssueMetadataPatch struct {
	Title, Summary, Number, Format, Writer, Penciller *string
	CoverDate                                         *string           // YYYY, YYYY-MM or YYYY-MM-DD, "" for none
	People                                            map[string]string // by PeopleFields
	At                                                int64             // as in SeriesMetadataPatch
}

// UpdateSeriesMetadata applies a partial patch to a series row and keeps the
// series_enrichment overlay consistent so that read-time merges reflect edits.
func (s *Store) UpdateSeriesMetadata(seriesID string, p SeriesMetadataPatch) error {
	_, err := s.TypeSeriesDetails(seriesID, p)
	return err
}

// TypeSeriesDetails is UpdateSeriesMetadata, and returns the fields that it left
// alone: someone typed there after p.At.
func (s *Store) TypeSeriesDetails(seriesID string, p SeriesMetadataPatch) (later []string, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if later, err = laterTyped(tx, seriesID, p.At, p.fields()); err != nil {
		return nil, err
	}
	p.drop(later)
	if len(p.fields()) == 0 {
		return later, nil
	}
	if err := updateSeriesTx(tx, seriesID, p); err != nil {
		return nil, err
	}
	return later, tx.Commit()
}

func updateSeriesTx(tx *sql.Tx, seriesID string, p SeriesMetadataPatch) error {
	if err := noteTypedAt(tx, seriesID, p.At, p.fields()); err != nil {
		return err
	}
	// Build dynamic UPDATE for the series row.
	set := []string{"updated_at = ?"}
	args := []any{time.Now().UnixMilli()}
	add := func(col string, v any) {
		set = append(set, col+" = ?")
		args = append(args, v)
	}
	if p.Name != nil {
		add("name", *p.Name)
		add("name_typed", 1)
	}
	if p.Publisher != nil {
		add("publisher", *p.Publisher)
	}
	if p.Writer != nil {
		add("writer", *p.Writer)
	}
	if p.Penciller != nil {
		add("penciller", *p.Penciller)
	}
	if p.Year != nil {
		add("year", *p.Year)
	}
	args = append(args, seriesID)
	if _, err := tx.Exec(`UPDATE series SET `+strings.Join(set, ", ")+` WHERE id = ?`, args...); err != nil {
		return err
	}

	// Replace genres if provided.
	if p.Genres != nil {
		if err := setGenresTx(tx, seriesID, typedGenres(*p.Genres)); err != nil {
			return err
		}
	}

	// Keep the read-time enrichment overlay in sync with any overlapping fields
	// (description, publisher, start_year, creators). If no enrichment row exists,
	// create a minimal 'manual' one with the required NOT NULL columns.
	needsEnrichmentUpdate := p.Description != nil || p.Publisher != nil || p.Year != nil || p.Writer != nil || p.Penciller != nil || p.Genres != nil
	if needsEnrichmentUpdate {
		now := time.Now().UnixMilli()
		if _, err := tx.Exec(`
			INSERT INTO series_enrichment(series_id, comicvine_volume_id, status, enriched_at)
			SELECT ?, 0, 'manual', ?
			WHERE NOT EXISTS (SELECT 1 FROM series_enrichment WHERE series_id = ?)`,
			seriesID, now, seriesID); err != nil {
			return err
		}
		eset := []string{}
		eargs := []any{}
		if p.Description != nil {
			eset = append(eset, "description = ?")
			eargs = append(eargs, *p.Description)
		}
		if p.Publisher != nil {
			eset = append(eset, "publisher = ?")
			eargs = append(eargs, *p.Publisher)
		}
		if p.Year != nil {
			eset = append(eset, "start_year = ?")
			eargs = append(eargs, *p.Year)
		}

		// The credits shown are the match's list, so what was typed goes in there.
		if p.Writer != nil || p.Penciller != nil {
			var existingJSON string
			_ = tx.QueryRow(`SELECT COALESCE(creators,'[]') FROM series_enrichment WHERE series_id = ?`, seriesID).Scan(&existingJSON)
			var creators []Creator
			if err := json.Unmarshal([]byte(existingJSON), &creators); err != nil {
				creators = nil
			}
			if p.Writer != nil {
				creators = typeCredit(creators, *p.Writer, "writer", WriterJob)
			}
			if p.Penciller != nil {
				creators = typeCredit(creators, *p.Penciller, "penciller", PencillerJob)
			}
			creatorsJSON, err := json.Marshal(creators)
			if err != nil {
				return err
			}
			eset = append(eset, "creators = ?")
			eargs = append(eargs, string(creatorsJSON))
		}

		if len(eset) > 0 {
			eargs = append(eargs, seriesID)
			if _, err := tx.Exec(`UPDATE series_enrichment SET `+strings.Join(eset, ", ")+` WHERE series_id = ?`, eargs...); err != nil {
				return err
			}
		}
		var manual []string
		if p.Description != nil {
			manual = append(manual, "description")
		}
		if p.Publisher != nil {
			manual = append(manual, "publisher")
		}
		if p.Year != nil {
			manual = append(manual, "start_year")
		}
		if p.Writer != nil {
			manual = append(manual, "writer")
		}
		if p.Penciller != nil {
			manual = append(manual, "penciller")
		}
		if p.Genres != nil {
			manual = append(manual, "genres")
		}
		return markManual(tx, "series_enrichment", "series_id", seriesID, manual...)
	}
	return nil
}

// typedGenres is a typed list with each genre once, however it's capitalized.
// A list the table refused would come back from the device again and again, with
// everything it still has to send stuck behind it.
func typedGenres(genres []string) []string {
	var out []string
	for _, g := range genres {
		g = strings.TrimSpace(g)
		if g != "" && !slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, g) }) {
			out = append(out, g)
		}
	}
	return out
}

// SeriesIDForComic returns the series_id for the given comic (issue) ID.
// Returns sql.ErrNoRows (wrapped) if the comic does not exist.
func (s *Store) SeriesIDForComic(comicID string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT series_id FROM issues WHERE id = ?`, comicID).Scan(&id)
	return id, err
}

// IssueIDsForSeries returns the IDs of all issues belonging to a series,
// ordered by position. Returns an empty slice (no error) if the series exists
// but has no issues; callers distinguish "not found" by checking len == 0.
func (s *Store) IssueIDsForSeries(seriesID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM issues WHERE series_id = ? ORDER BY position`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// UpdateIssueMetadata applies a partial patch to an issue row and keeps the
// issue_enrichment overlay consistent for title/summary.
func (s *Store) UpdateIssueMetadata(comicID string, p IssueMetadataPatch) error {
	_, err := s.TypeComicDetails(comicID, p)
	return err
}

// TypeComicDetails is UpdateIssueMetadata, and returns the fields that it left
// alone: someone typed there after p.At.
func (s *Store) TypeComicDetails(comicID string, p IssueMetadataPatch) (later []string, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if later, err = laterTyped(tx, comicID, p.At, p.fields()); err != nil {
		return nil, err
	}
	p.drop(later)
	if len(p.fields()) == 0 {
		return later, nil
	}
	if err := updateIssueTx(tx, comicID, p); err != nil {
		return nil, err
	}
	return later, tx.Commit()
}

func updateIssueTx(tx *sql.Tx, comicID string, p IssueMetadataPatch) error {
	if err := noteTypedAt(tx, comicID, p.At, p.fields()); err != nil {
		return err
	}

	// Build dynamic UPDATE for the issues row (number, format, writer, penciller).
	set := []string{}
	args := []any{}
	add := func(col string, v any) {
		set = append(set, col+" = ?")
		args = append(args, v)
	}
	if p.Number != nil {
		add("number", *p.Number)
	}
	if p.Format != nil {
		add("format", strings.ToLower(*p.Format))
	}
	if p.Writer != nil {
		add("writer", *p.Writer)
	}
	if p.Penciller != nil {
		add("penciller", *p.Penciller)
	}
	if len(set) > 0 {
		args = append(args, comicID)
		if _, err := tx.Exec(`UPDATE issues SET `+strings.Join(set, ", ")+` WHERE id = ?`, args...); err != nil {
			return err
		}
	}
	if p.Number != nil {
		if err := reorderOf(tx, comicID); err != nil {
			return err
		}
	}

	// Keep issue_enrichment overlay in sync for title/summary, and note there
	// that the number or format was typed.
	// If no enrichment row exists, create a minimal one with required NOT NULL columns.
	if p.Title != nil || p.Summary != nil || p.Number != nil || p.Format != nil || p.CoverDate != nil || len(p.People) > 0 {
		now := time.Now().UnixMilli()
		if _, err := tx.Exec(`
			INSERT INTO issue_enrichment(issue_id, comicvine_issue_id, enriched_at)
			SELECT ?, 0, ?
			WHERE NOT EXISTS (SELECT 1 FROM issue_enrichment WHERE issue_id = ?)`,
			comicID, now, comicID); err != nil {
			return err
		}
		eset := []string{}
		eargs := []any{}
		if p.Title != nil {
			eset = append(eset, "title = ?")
			eargs = append(eargs, *p.Title)
		}
		if p.Summary != nil {
			eset = append(eset, "summary = ?")
			eargs = append(eargs, *p.Summary)
		}
		if p.CoverDate != nil {
			eset = append(eset, "cover_date = ?")
			eargs = append(eargs, *p.CoverDate)
		}
		if len(p.People) > 0 {
			people, err := typePeopleTx(tx, comicID, p.People)
			if err != nil {
				return err
			}
			eset = append(eset, "people = ?")
			eargs = append(eargs, people)
		}
		if len(eset) > 0 {
			eargs = append(eargs, comicID)
			if _, err := tx.Exec(`UPDATE issue_enrichment SET `+strings.Join(eset, ", ")+` WHERE issue_id = ?`, eargs...); err != nil {
				return err
			}
		}
		var manual []string
		if p.Title != nil {
			manual = append(manual, "title")
		}
		if p.Summary != nil {
			manual = append(manual, "summary")
		}
		if p.Number != nil {
			manual = append(manual, "number")
		}
		if p.Format != nil {
			manual = append(manual, "format")
		}
		if p.CoverDate != nil {
			manual = append(manual, "cover_date")
		}
		for _, f := range PeopleFields {
			if _, ok := p.People[f]; ok {
				manual = append(manual, f)
			}
		}
		if err := markManual(tx, "issue_enrichment", "issue_id", comicID, manual...); err != nil {
			return err
		}
	}

	return nil
}

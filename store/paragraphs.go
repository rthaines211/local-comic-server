package store

import "database/sql"

// Respelled is a text from ComicVine that is to be shown another way.
type Respelled struct {
	Issue   int // ComicVine's number, 0 for the series' own description
	Was, Is string
}

// Respell puts new texts in place of a series' old ones, where those are still as they
// were and nobody typed them.
func (s *Store) Respell(seriesID string, texts []Respelled) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed := false
	for _, t := range texts {
		if t.Was == t.Is {
			continue
		}
		var res sql.Result
		if t.Issue == 0 {
			res, err = tx.Exec(`UPDATE series_enrichment SET description = ? WHERE series_id = ? AND description = ?
				AND COALESCE(manual_fields, '') NOT LIKE '%"description"%'`, t.Is, seriesID, t.Was)
		} else {
			res, err = tx.Exec(`UPDATE issue_enrichment SET summary = ? WHERE comicvine_issue_id = ? AND summary = ?
				AND COALESCE(manual_fields, '') NOT LIKE '%"summary"%' AND issue_id IN (SELECT id FROM issues WHERE series_id = ?)`,
				t.Is, t.Issue, t.Was, seriesID)
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}
	}
	if changed {
		if _, err := tx.Exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id = ?`, seriesID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// resendParagraphs has devices read the series again whose texts are kept as HTML of
// more than one paragraph: they were sent on one line before.
func resendParagraphs(db *sql.DB) error {
	const more = ` LIKE '%<p%<p%'`
	_, err := db.Exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP
		WHERE id IN (SELECT series_id FROM series_enrichment WHERE description` + more + `)
		OR id IN (SELECT i.series_id FROM issues i JOIN issue_enrichment e ON e.issue_id = i.id WHERE e.summary` + more + `)`)
	return err
}

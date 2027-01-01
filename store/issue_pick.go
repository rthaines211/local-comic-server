package store

import (
	"database/sql"
	"errors"
	"time"
)

// A comic whose number says too little (a variant, an extra, a book named after its
// story) gets its details from the issue that someone picked for it. Such a pick
// outlasts another match of the series, and no match writes over its details
// (UpsertIssueEnrichment, clearIssueMatchTx).
const issuePickSchema = `
	CREATE TABLE IF NOT EXISTS issue_pick (
		issue_id  TEXT PRIMARY KEY REFERENCES issues(id) ON DELETE CASCADE,
		volume_id INTEGER NOT NULL, -- ComicVine's, 0 for no issue at all
		vine_id   INTEGER NOT NULL,
		picked_at INTEGER NOT NULL -- unix ms
	);
	CREATE TABLE IF NOT EXISTS name_offers (
		series_id TEXT PRIMARY KEY REFERENCES series(id) ON DELETE CASCADE,
		name      TEXT NOT NULL,            -- the match's
		was       TEXT NOT NULL DEFAULT '', -- the name before it was taken, '' when it wasn't
		was_typed INTEGER NOT NULL DEFAULT 0
	);`

// notPicked is a condition on issueID that no person picked its issue.
func notPicked(issueID string) string {
	return `NOT EXISTS (SELECT 1 FROM issue_pick WHERE issue_id = ` + issueID + `)`
}

// IssuePick is the ComicVine issue someone picked for a comic, 0 for none of them.
type IssuePick struct {
	VolumeID int `json:"volume_id"`
	IssueID  int `json:"issue_id"`
}

func (s *Store) GetIssuePick(comicID string) (*IssuePick, error) {
	var p IssuePick
	err := s.db.QueryRow(`SELECT volume_id, vine_id FROM issue_pick WHERE issue_id = ?`, comicID).Scan(&p.VolumeID, &p.IssueID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// PickIssue gives a comic the details of the issue someone picked, e, in place of any
// it has. What they typed stays.
func (s *Store) PickIssue(p IssuePick, e IssueEnrichment, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM issue_pick WHERE issue_id = ?`, e.IssueID); err != nil {
		return err
	}
	if err := clearIssueMatchTx(tx, `issue_id = ?`, e.IssueID); err != nil {
		return err
	}
	e.VineID, e.EnrichedAt = p.IssueID, now.UnixMilli()
	if p.IssueID != 0 {
		if err := upsertIssueEnrichment(tx, e); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO issue_pick (issue_id, volume_id, vine_id, picked_at) VALUES (?, ?, ?, ?)`,
		e.IssueID, p.VolumeID, p.IssueID, now.UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

// UnpickIssue takes the pick back, with its details. The match's are to be written then.
func (s *Store) UnpickIssue(comicID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM issue_pick WHERE issue_id = ?`, comicID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := clearIssueMatchTx(tx, `issue_id = ?`, comicID); err != nil {
		return err
	}
	return tx.Commit()
}

// NamedSeries is a series by its id and name.
type NamedSeries struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// OthersMatchedTo lists the other series that have their details from the same volume.
func (s *Store) OthersMatchedTo(seriesID, source, volumeID string) ([]NamedSeries, error) {
	rows, err := s.db.Query(`
		SELECT s.id, s.name FROM series s
		LEFT JOIN series_match m ON m.series_id = s.id AND m.state = 'confirmed' AND m.volume_id <> ''
		LEFT JOIN series_enrichment e ON e.series_id = s.id
		WHERE s.id <> ?1 AND s.id NOT IN `+hiddenSeries+`
			AND s.id NOT IN (SELECT annual_id FROM series_annuals WHERE joined > 0 AND ?1 IN (parent_id, annual_id))
			AND CASE WHEN m.series_id IS NOT NULL THEN m.source = ?2 AND m.volume_id = ?3
			WHEN ?2 = 'comicvine' THEN e.comicvine_volume_id = CAST(?3 AS INTEGER) AND e.comicvine_volume_id > 0
			ELSE e.gcd_series_id = CAST(?3 AS INTEGER) AND e.gcd_series_id > 0 END
		ORDER BY s.name COLLATE NOCASE, s.id`, seriesID, source, volumeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NamedSeries
	for rows.Next() {
		var n NamedSeries
		if err := rows.Scan(&n.ID, &n.Name); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// NameOffered is whether someone has answered whether a series takes its match's name.
func (s *Store) NameOffered(seriesID, name string) (bool, error) {
	var yes bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM name_offers WHERE series_id = ? AND name = ?)`, seriesID, name).Scan(&yes)
	return yes, err
}

// AnswerNameOffer notes the answer, and with take gives the series the name. The folder
// keeps its own.
func (s *Store) AnswerNameOffer(seriesID, name string, take bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	was := `''`
	if take {
		was = `name`
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO name_offers (series_id, name, was, was_typed)
		SELECT id, ?, `+was+`, name_typed FROM series WHERE id = ?`, name, seriesID); err != nil {
		return err
	}
	if take {
		if _, err := tx.Exec(`UPDATE series SET name = ?, name_typed = 1 WHERE id = ?`, name, seriesID); err != nil {
			return err
		}
		if err := touchTx(tx, seriesID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TakeNameBack gives a series the name it had before AnswerNameOffer. ErrNotFound when
// it has got another since.
func (s *Store) TakeNameBack(seriesID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE series SET name = o.was, name_typed = o.was_typed
		FROM (SELECT * FROM name_offers WHERE series_id = ?1) o WHERE series.id = ?1 AND o.was <> '' AND series.name = o.name`, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(`UPDATE name_offers SET was = '' WHERE series_id = ?`, seriesID); err != nil {
		return err
	}
	if err := touchTx(tx, seriesID); err != nil {
		return err
	}
	return tx.Commit()
}

// PickedIssues is which comics of a series have an issue that someone picked.
func (s *Store) PickedIssues(seriesID string) (map[string]bool, error) {
	ids, err := queryStrings(s.db, `SELECT p.issue_id FROM issue_pick p JOIN issues i ON i.id = p.issue_id WHERE i.series_id = ?`, seriesID)
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

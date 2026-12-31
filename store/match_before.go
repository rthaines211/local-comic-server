package store

import (
	"database/sql"
	"errors"
)

// What a series was thought to be before a person picked its match, for an undo
// to go back to: LCS's own guess and what tied each issue to it. Without it the
// picked series stayed on as the guess.
const matchBeforeSchema = `
	CREATE TABLE IF NOT EXISTS series_match_before (
		series_id    TEXT PRIMARY KEY REFERENCES series(id) ON DELETE CASCADE,
		source       TEXT NOT NULL,
		volume_id    TEXT NOT NULL,
		state        TEXT NOT NULL,
		confidence   REAL NOT NULL,
		margin       REAL NOT NULL,
		method       TEXT NOT NULL,
		candidates   TEXT NOT NULL,
		penalties    TEXT NOT NULL,
		match_failed INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS issue_match_before (
		issue_id    TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
		source      TEXT NOT NULL,
		upstream_id TEXT NOT NULL,
		state       TEXT NOT NULL,
		confidence  REAL NOT NULL,
		method      TEXT NOT NULL,
		PRIMARY KEY (issue_id, source, upstream_id)
	);`

const issuesOfSeries = `issue_id IN (SELECT id FROM issues WHERE series_id = ?)`

// KeepMatchBefore notes what a pick takes the place of: before, nil for nothing
// yet, and its issues' matches. One that was confirmed is no guess, so then an
// earlier note stays.
func (s *Store) KeepMatchBefore(seriesID string, before *SeriesMatch, issues []IssueMatch) error {
	if before == nil {
		before = &SeriesMatch{Source: SourceComicVine, State: MatchStateNoMatch, Candidates: "[]", Penalties: "{}"}
	}
	if before.State == MatchStateConfirmed {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := forgetMatchBeforeTx(tx, seriesID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO series_match_before
			(series_id, source, volume_id, state, confidence, margin, method, candidates, penalties, match_failed)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, seriesID, before.Source, before.VolumeID, before.State, before.Confidence,
		before.Margin, before.Method, before.Candidates, before.Penalties, before.MatchFailed); err != nil {
		return err
	}
	for _, m := range issues {
		if _, err := tx.Exec(`INSERT INTO issue_match_before (issue_id, source, upstream_id, state, confidence, method)
			SELECT id, ?, ?, ?, ?, ? FROM issues WHERE id = ?`,
			m.Source, m.UpstreamID, m.State, m.Confidence, m.Method, m.IssueID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func forgetMatchBeforeTx(tx *sql.Tx, seriesID string) error {
	if _, err := tx.Exec(`DELETE FROM issue_match_before WHERE `+issuesOfSeries, seriesID); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM series_match_before WHERE series_id = ?`, seriesID)
	return err
}

// RestoreMatchBefore puts back what KeepMatchBefore noted. It is false when
// nothing was, and then nothing changes.
func (s *Store) RestoreMatchBefore(seriesID string, nowMs int64) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var one int
	err = tx.QueryRow(`SELECT 1 FROM series_match_before WHERE series_id = ?`, seriesID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, q := range []string{
		`DELETE FROM issue_match WHERE ` + issuesOfSeries,
		`DELETE FROM series_match WHERE series_id = ?`,
		`INSERT INTO issue_match (issue_id, source, upstream_id, state, confidence, method)
			SELECT issue_id, source, upstream_id, state, confidence, method FROM issue_match_before WHERE ` + issuesOfSeries,
	} {
		if _, err := tx.Exec(q, seriesID); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO series_match
			(series_id, source, volume_id, state, confidence, margin, method, candidates, penalties, match_failed, updated_at)
		SELECT series_id, source, volume_id, state, confidence, margin, method, candidates, penalties, match_failed, ?
		FROM series_match_before WHERE series_id = ?`, nowMs, seriesID); err != nil {
		return false, err
	}
	if err := forgetMatchBeforeTx(tx, seriesID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

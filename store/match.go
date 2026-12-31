package store

import (
	"database/sql"
	"errors"
	"strings"
)

// Match states. The reviewer's job differs in each, so they are distinct
// rather than collapsed into a confidence number.
const (
	MatchStateConfirmed      = "confirmed"       // human-approved
	MatchStateHighConfidence = "high_confidence" // passed floor and margin; bulk-confirmable
	MatchStateAmbiguous      = "ambiguous"       // several plausible, or a pin that disagreed
	MatchStateLowConfidence  = "low_confidence"  // one candidate, weak score
	MatchStateNoMatch        = "no_match"        // nothing above the floor
	MatchStateCollection     = "collection"      // collection folder: per-file volumes, no folder volume
)

const SourceComicVine = "comicvine"
const SourceMetron = "metron"
const SourceGCD = "gcd"

type SeriesMatch struct {
	SeriesID    string  `json:"series_id"`
	Source      string  `json:"source"`
	VolumeID    string  `json:"volume_id"`
	State       string  `json:"state"`
	Confidence  float64 `json:"confidence"`
	Margin      float64 `json:"margin"`
	Method      string  `json:"method"`
	Candidates  string  `json:"candidates"` // raw JSON array
	Penalties   string  `json:"penalties"`  // raw JSON object
	DontMatch   bool    `json:"dont_match"`
	MatchFailed bool    `json:"match_failed"`
	ConfirmedAt int64   `json:"confirmed_at"`
	ConfirmedBy string  `json:"confirmed_by"`
	UpdatedAt   int64   `json:"updated_at"`
}

type IssueMatch struct {
	IssueID    string  `json:"issue_id"`
	Source     string  `json:"source"`
	UpstreamID string  `json:"upstream_id"`
	State      string  `json:"state"`
	Confidence float64 `json:"confidence"`
	Method     string  `json:"method"`
}

// UpsertSeriesMatch writes match state for a series. It deliberately preserves
// dont_match and confirmed_at: those record human decisions, and a later
// matcher pass must never silently discard them.
func (s *Store) UpsertSeriesMatch(m SeriesMatch) error {
	if m.Candidates == "" {
		m.Candidates = "[]"
	}
	if m.Penalties == "" {
		m.Penalties = "{}"
	}
	_, err := s.db.Exec(`
		INSERT INTO series_match
			(series_id, source, volume_id, state, confidence, margin, method,
			 candidates, penalties, dont_match, match_failed, confirmed_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(series_id) DO UPDATE SET
			source       = excluded.source,
			volume_id    = excluded.volume_id,
			state        = excluded.state,
			confidence   = excluded.confidence,
			margin       = excluded.margin,
			method       = excluded.method,
			candidates   = excluded.candidates,
			penalties    = excluded.penalties,
			match_failed = excluded.match_failed,
			updated_at   = excluded.updated_at`,
		m.SeriesID, m.Source, m.VolumeID, m.State, m.Confidence, m.Margin, m.Method,
		m.Candidates, m.Penalties, m.DontMatch, m.MatchFailed, m.ConfirmedAt, m.UpdatedAt)
	return err
}

const seriesMatchSelect = `
	SELECT series_id, source, volume_id, state, confidence, margin, method,
	       candidates, penalties, dont_match, match_failed, confirmed_at, confirmed_by, updated_at
	  FROM series_match`

func scanSeriesMatch(sc interface{ Scan(...any) error }) (*SeriesMatch, error) {
	var m SeriesMatch
	err := sc.Scan(&m.SeriesID, &m.Source, &m.VolumeID, &m.State, &m.Confidence,
		&m.Margin, &m.Method, &m.Candidates, &m.Penalties, &m.DontMatch,
		&m.MatchFailed, &m.ConfirmedAt, &m.ConfirmedBy, &m.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) GetSeriesMatch(seriesID string) (*SeriesMatch, error) {
	m, err := scanSeriesMatch(s.db.QueryRow(seriesMatchSelect+` WHERE series_id = ?`, seriesID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Store) ListSeriesMatchesByState(state string) ([]SeriesMatch, error) {
	rows, err := s.db.Query(seriesMatchSelect+` WHERE state = ? ORDER BY series_id`, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SeriesMatch
	for rows.Next() {
		m, err := scanSeriesMatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// ReviewStates are the match states a human still has to look at.
var ReviewStates = []string{MatchStateHighConfidence, MatchStateAmbiguous, MatchStateNoMatch, MatchStateCollection}

// ListReviewQueue returns matches in any of states that are not flagged
// dont_match, ordered by series_id. The one definition of "needs review".
func (s *Store) ListReviewQueue(states ...string) ([]SeriesMatch, error) {
	if len(states) == 0 {
		return nil, nil
	}
	args := make([]any, len(states))
	for i, st := range states {
		args[i] = st
	}
	rows, err := s.db.Query(seriesMatchSelect+` WHERE dont_match = 0 AND state IN (?`+
		strings.Repeat(",?", len(states)-1)+`) AND series_id NOT IN `+hiddenSeries+` ORDER BY series_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SeriesMatch
	for rows.Next() {
		m, err := scanSeriesMatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

func (s *Store) CountSeriesMatchesByState() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT state, COUNT(*) FROM series_match GROUP BY state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return nil, err
		}
		counts[state] = n
	}
	return counts, rows.Err()
}

func (s *Store) ConfirmSeriesMatch(seriesID string, nowMs int64) error {
	return s.ConfirmSeriesMatchBy(seriesID, "human", nowMs)
}

// ConfirmSeriesMatchBy records who confirmed: "human" (console) or
// "pipeline" (auto-confirm), so the console can badge the latter.
func (s *Store) ConfirmSeriesMatchBy(seriesID, by string, nowMs int64) error {
	res, err := s.db.Exec(`
		UPDATE series_match SET state = ?, confirmed_at = ?, updated_at = ?, confirmed_by = ?
		 WHERE series_id = ?`, MatchStateConfirmed, nowMs, nowMs, by, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSeriesMatchState sets a series match back to a specific state, e.g. when
// a human unconfirms a previously-confirmed match. confirmed_at is zeroed
// since the series is no longer human-approved.
func (s *Store) SetSeriesMatchState(seriesID, state string, nowMs int64) error {
	res, err := s.db.Exec(`
		UPDATE series_match SET state = ?, confirmed_at = 0, updated_at = ?
		 WHERE series_id = ?`, state, nowMs, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSeriesMatchVolume records a human's volume choice from the console's
// volume picker and the dump it came from. Source travels with the id:
// ComicVine and GCD id spaces overlap. Penalties/state are recomputed
// separately (match.Reverify).
func (s *Store) SetSeriesMatchVolume(seriesID, source, volumeID, method string, nowMs int64) error {
	res, err := s.db.Exec(`
		UPDATE series_match SET source = ?, volume_id = ?, method = ?, updated_at = ?
		 WHERE series_id = ?`, source, volumeID, method, nowMs, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateSeriesMatchReview writes the recomputed review fields after a human
// action changed the underlying issue matches. It deliberately leaves method,
// confidence, dont_match and confirmed_at alone.
func (s *Store) UpdateSeriesMatchReview(seriesID, volumeID, state, penalties string, nowMs int64) error {
	if penalties == "" {
		penalties = "{}"
	}
	res, err := s.db.Exec(`
		UPDATE series_match SET volume_id = ?, state = ?, penalties = ?, updated_at = ?
		 WHERE series_id = ?`, volumeID, state, penalties, nowMs, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ReplaceIssueMatch swaps out all of an issue's matches for the source in one
// transaction. Plain UpsertIssueMatch can't do this: its conflict key includes
// upstream_id, so re-pinning to a different upstream would add a second row
// instead of replacing the wrong one.
func (s *Store) ReplaceIssueMatch(m IssueMatch) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM issue_match WHERE issue_id = ? AND source = ?`,
		m.IssueID, m.Source); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO issue_match (issue_id, source, upstream_id, state, confidence, method)
		VALUES (?, ?, ?, ?, ?, ?)`,
		m.IssueID, m.Source, m.UpstreamID, m.State, m.Confidence, m.Method); err != nil {
		return err
	}
	return tx.Commit()
}

// RestoreSeriesMatch puts a series' match and its issues' matches back as they
// were, for a pick that didn't take. A nil m removes the match.
func (s *Store) RestoreSeriesMatch(seriesID string, m *SeriesMatch, issues []IssueMatch) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		DELETE FROM issue_match
		 WHERE issue_id IN (SELECT id FROM issues WHERE series_id = ?)`, seriesID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM series_match WHERE series_id = ?`, seriesID); err != nil {
		return err
	}
	if m != nil {
		if _, err := tx.Exec(`
			INSERT INTO series_match
				(series_id, source, volume_id, state, confidence, margin, method, candidates,
				 penalties, dont_match, match_failed, confirmed_at, confirmed_by, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			seriesID, m.Source, m.VolumeID, m.State, m.Confidence, m.Margin, m.Method, m.Candidates,
			m.Penalties, m.DontMatch, m.MatchFailed, m.ConfirmedAt, m.ConfirmedBy, m.UpdatedAt); err != nil {
			return err
		}
	}
	for _, im := range issues {
		if _, err := tx.Exec(`
			INSERT INTO issue_match (issue_id, source, upstream_id, state, confidence, method)
			VALUES (?, ?, ?, ?, ?, ?)`,
			im.IssueID, im.Source, im.UpstreamID, im.State, im.Confidence, im.Method); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) SetDontMatch(seriesID string, dontMatch bool) error {
	res, err := s.db.Exec(`UPDATE series_match SET dont_match = ? WHERE series_id = ?`,
		dontMatch, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FirstMatchedIssue is the earliest-position issue in a series that has a
// recorded issue match, used by the queue list to show a representative
// cover pair per row.
type FirstMatchedIssue struct {
	SeriesID string
	IssueID  string
	// Source names the dump UpstreamID lives in: the id spaces overlap, so
	// resolving it against the wrong one silently returns another issue.
	Source     string
	UpstreamID string
}

// ListFirstMatchedIssuesByState returns, for every series currently in the
// given queue state, its earliest-position matched issue. It is one query for
// the whole queue rather than one per row, so the list page can show cover
// thumbnails without an N+1 against issues/issue_match.
func (s *Store) ListFirstMatchedIssuesByState(state string) (map[string]FirstMatchedIssue, error) {
	rows, err := s.db.Query(`
		SELECT i.series_id, i.id, im.source, im.upstream_id
		  FROM series_match sm
		  JOIN issues i ON i.series_id = sm.series_id
		  JOIN issue_match im ON im.issue_id = i.id
		 WHERE sm.state = ?
		 ORDER BY i.series_id, i.position`, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]FirstMatchedIssue)
	for rows.Next() {
		var fm FirstMatchedIssue
		if err := rows.Scan(&fm.SeriesID, &fm.IssueID, &fm.Source, &fm.UpstreamID); err != nil {
			return nil, err
		}
		// Rows arrive ordered by position, so the first one seen per series is
		// its earliest matched issue; later rows for the same series are noise.
		if _, ok := out[fm.SeriesID]; !ok {
			out[fm.SeriesID] = fm
		}
	}
	return out, rows.Err()
}

func (s *Store) UpsertIssueMatch(m IssueMatch) error {
	_, err := s.db.Exec(`
		INSERT INTO issue_match (issue_id, source, upstream_id, state, confidence, method)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(issue_id, source, upstream_id) DO UPDATE SET
			state      = excluded.state,
			confidence = excluded.confidence,
			method     = excluded.method`,
		m.IssueID, m.Source, m.UpstreamID, m.State, m.Confidence, m.Method)
	return err
}

// DeleteIssueMatchesForSeries drops every issue_match row under a series. A
// human re-pinning a folder into a different dump replaces the machine's
// answer for the whole folder, rather than leaving the old source's rows
// beside the new ones.
func (s *Store) DeleteIssueMatchesForSeries(seriesID string) error {
	_, err := s.db.Exec(`
		DELETE FROM issue_match
		 WHERE issue_id IN (SELECT id FROM issues WHERE series_id = ?)`, seriesID)
	return err
}

// MatchedWithoutDetails returns the comics of a series that are matched to a
// ComicVine issue and have no details from one, with that issue.
func (s *Store) MatchedWithoutDetails(seriesID string) (map[string]string, error) {
	rows, err := s.db.Query(`
		SELECT im.issue_id, im.upstream_id FROM issue_match im JOIN issues i ON i.id = im.issue_id
		WHERE i.series_id = ? AND im.source = ? AND NOT EXISTS (
			SELECT 1 FROM issue_enrichment e WHERE e.issue_id = im.issue_id AND e.comicvine_issue_id <> 0) AND `+notPicked("im.issue_id"),
		seriesID, SourceComicVine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var issue, upstream string
		if err := rows.Scan(&issue, &upstream); err != nil {
			return nil, err
		}
		out[issue] = upstream
	}
	return out, rows.Err()
}

// MatchedWith is the matching data file the library was last matched with by
// itself, and when: changes noted before that are dealt with.
func (s *Store) MatchedWith() (file string, at int64, err error) {
	err = s.db.QueryRow(`SELECT file, at FROM matched_with`).Scan(&file, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	return file, at, err
}

func (s *Store) SetMatchedWith(file string, at int64) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO matched_with (one, file, at) VALUES (1, ?, ?)`, file, at)
	return err
}

// ListChangedSince returns the series with comics that came or changed since at,
// and when.
func (s *Store) ListChangedSince(at int64) (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT series_id, added_at FROM pipeline_pending WHERE added_at >= ?`, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var added int64
		if err := rows.Scan(&id, &added); err != nil {
			return nil, err
		}
		out[id] = added
	}
	return out, rows.Err()
}

// TakeOverVineMatches gives the series matched with only a ComicVine key the same
// match for a matching data file, and leaves alone those a person said have none:
// choosing a file is no reason to ask again. A match from a data file stays, but for
// a guess of the very same series, and for series the file has nothing for or only the
// other database's guess.
func (s *Store) TakeOverVineMatches(nowMs int64) error {
	if _, err := s.db.Exec(`
		INSERT INTO series_match (series_id, source, volume_id, state, method, candidates, penalties, confirmed_at, confirmed_by, updated_at)
		SELECT e.series_id, ?, CAST(e.comicvine_volume_id AS TEXT), ?, '', '[]', '{}', ?, CASE e.status WHEN 'confirmed' THEN 'human' ELSE 'pipeline' END, ?
		FROM series_enrichment e
		WHERE e.comicvine_volume_id > 0 AND NOT EXISTS (SELECT 1 FROM series_match m WHERE m.series_id = e.series_id)`,
		SourceComicVine, MatchStateConfirmed, nowMs, nowMs); err != nil {
		return err
	}
	if _, err := s.db.Exec(`
		UPDATE series_match SET source = ?1, volume_id = CAST(e.comicvine_volume_id AS TEXT), state = ?2, method = '', penalties = '{}',
			confirmed_at = ?3, confirmed_by = CASE e.status WHEN 'confirmed' THEN 'human' ELSE 'pipeline' END, updated_at = ?3
		FROM series_enrichment e
		WHERE e.series_id = series_match.series_id AND e.comicvine_volume_id > 0 AND e.status IN ('auto', 'confirmed')
		  AND series_match.dont_match = 0 AND series_match.state NOT IN (?2, ?4)
		  AND (series_match.volume_id = '' OR series_match.source = ?1 AND series_match.volume_id = CAST(e.comicvine_volume_id AS TEXT)
		       OR series_match.source = ?5 AND series_match.method <> 'human_volume')`,
		SourceComicVine, MatchStateConfirmed, nowMs, MatchStateCollection, SourceGCD); err != nil {
		return err
	}
	_, err := s.db.Exec(`
		INSERT INTO series_match (series_id, source, volume_id, state, method, candidates, penalties, dont_match, updated_at)
		SELECT es.series_id, ?, '', ?, '', '[]', '{}', 1, ?
		FROM enrichment_state es JOIN series s ON s.id = es.series_id
		WHERE es.status = 'skipped' AND NOT EXISTS (SELECT 1 FROM series_match m WHERE m.series_id = es.series_id)`,
		SourceComicVine, MatchStateNoMatch, nowMs)
	return err
}

func (s *Store) ListIssueMatchesForSeries(seriesID string) ([]IssueMatch, error) {
	rows, err := s.db.Query(`
		SELECT im.issue_id, im.source, im.upstream_id, im.state, im.confidence, im.method
		  FROM issue_match im
		  JOIN issues i ON i.id = im.issue_id
		 WHERE i.series_id = ?
		 ORDER BY i.position, im.upstream_id`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []IssueMatch
	for rows.Next() {
		var m IssueMatch
		if err := rows.Scan(&m.IssueID, &m.Source, &m.UpstreamID, &m.State,
			&m.Confidence, &m.Method); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SureIssueMatches is the one issue that a comic is matched to for certain, by the
// comic's id. A book that holds several issues isn't in it.
func (s *Store) SureIssueMatches() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT issue_id, MIN(source || ':' || upstream_id) FROM issue_match
		WHERE state IN (?, ?) AND source = 'comicvine' AND `+notPicked("issue_match.issue_id")+` GROUP BY issue_id HAVING COUNT(*) = 1`, MatchStateConfirmed, MatchStateHighConfidence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, issue string
		if err := rows.Scan(&id, &issue); err != nil {
			return nil, err
		}
		out[id] = issue
	}
	return out, rows.Err()
}

// MatchedSeries is a series that LCS matched by itself.
type MatchedSeries struct {
	SeriesID, Name        string
	Year, Issues          int
	Source, VolumeID      string
	VolumeName, Publisher string // as noted with the match, "" when they weren't
	VolumeYear            int
	At                    int64
}

// ListMatchedByItself returns the series that were matched without a person, the
// newest first. data says that a matching data file decides, not a key alone.
func (s *Store) ListMatchedByItself(data bool) ([]MatchedSeries, error) {
	q := `SELECT s.id, s.name, COALESCE(s.year, 0), 'comicvine', CAST(e.comicvine_volume_id AS TEXT), e.volume_name, e.publisher, e.start_year, e.enriched_at AS at
		FROM series_enrichment e JOIN series s ON s.id = e.series_id WHERE e.status = 'auto' AND e.comicvine_volume_id > 0`
	if data {
		q = `SELECT s.id, s.name, COALESCE(s.year, 0), m.source, m.volume_id, COALESCE(e.volume_name, ''), COALESCE(e.publisher, ''), COALESCE(e.start_year, 0), m.confirmed_at AS at
		FROM series_match m JOIN series s ON s.id = m.series_id LEFT JOIN series_enrichment e ON e.series_id = m.series_id
		WHERE m.state = 'confirmed' AND m.confirmed_by = 'pipeline' AND m.dont_match = 0 AND m.volume_id <> ''`
	}
	rows, err := s.db.Query(`SELECT q.*, (SELECT COUNT(*) FROM issues i WHERE i.series_id = q.id) FROM (` + q + `) q WHERE q.id NOT IN ` + hiddenSeries + ` ORDER BY at DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MatchedSeries
	for rows.Next() {
		var m MatchedSeries
		if err := rows.Scan(&m.SeriesID, &m.Name, &m.Year, &m.Source, &m.VolumeID, &m.VolumeName, &m.Publisher, &m.VolumeYear, &m.At, &m.Issues); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListSetAside returns the series that a person said have no match, by name. data
// is whether a matching data file decides.
func (s *Store) ListSetAside(data bool) ([]MatchedSeries, error) {
	where := `s.id IN (SELECT series_id FROM enrichment_state WHERE status IN ('skipped', 'skipped_manual'))`
	if data {
		where = `s.id IN (SELECT series_id FROM series_match WHERE dont_match = 1)`
	}
	rows, err := s.db.Query(`SELECT s.id, s.name, COALESCE(s.year, 0), (SELECT COUNT(*) FROM issues i WHERE i.series_id = s.id)
		FROM series s WHERE ` + where + ` AND s.id NOT IN ` + hiddenSeries + ` ORDER BY s.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MatchedSeries
	for rows.Next() {
		var m MatchedSeries
		if err := rows.Scan(&m.SeriesID, &m.Name, &m.Year, &m.Issues); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Creator is one role-tagged creator from ComicVine person_credits.
// Stored as JSON in series_enrichment.creators and serialized as-is
// into library/sync responses.
type Creator struct {
	ID   int64  `json:"id,omitempty"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type SeriesEnrichment struct {
	SeriesID        string
	VolumeID        int
	VolumeName      string
	Description     string
	Publisher       string
	StartYear       int
	Creators        string // JSON: []Creator
	Genre           string
	GCDSeriesID     int
	SecondarySource string
	Status          string // 'auto' | 'confirmed'
	EnrichedAt      int64  // unix ms
}

type IssueEnrichment struct {
	IssueID    string
	VineID     int
	Title      string
	Summary    string
	CoverDate  string // ISO date "2012-03-14"
	PageCount  float64
	Characters string // JSON: [{"name":…}], "[]" when empty
	// Creators is who made this issue, as JSON []Creator, "" when only the
	// series' are known.
	Creators   string
	EnrichedAt int64
	// Only from ListIssueDetails: what the comic's file has and says.
	FilePages                 int
	FileCharacters, FileTeams []string
}

type EnrichmentState struct {
	SeriesID string
	// Status values:
	//   queued          — eligible for the worker to process
	//   pending_review  — candidates surfaced for user choice
	//   enriched        — worker applied enrichment from ComicVine
	//   unmatched       — no viable ComicVine match found
	//   skipped         — explicitly skipped (e.g. series deleted during processing)
	//   skipped_manual  — no longer set: older versions gave up on a series
	//                     someone had typed a detail of (RequeueTypedSeries)
	Status         string
	Candidates     string // JSON array, '[]' when none
	ChosenVolumeID int
	Attempts       int
	LastAttemptAt  int64
	Failure        string // why looking it up was given up, '' when it wasn't
}

// EnqueueMissingEnrichment inserts a 'queued' state row for every series
// that has no enrichment state yet. Returns the number of rows added.
func (s *Store) EnqueueMissingEnrichment() (int, error) {
	res, err := s.db.Exec(`
		INSERT INTO enrichment_state (series_id, status)
		SELECT id, 'queued' FROM series
		WHERE id NOT IN (SELECT series_id FROM enrichment_state)
	`)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// A series ComicVine had nothing for is asked about again after askAgain, then
// after twice that and so on up to eight times: a new series isn't on ComicVine
// yet, and later it is.
const askAgain = 21 * 24 * time.Hour

// againAt is when, in unix ms. A person who took a match off, or said there is
// none, leaves no last attempt: that series is theirs.
var againAt = fmt.Sprintf(`(last_attempt_at + (%d << MIN(MAX(attempts - 1, 0), 3)))`, askAgain.Milliseconds())

func againAfter(attempts int) time.Duration { return askAgain << min(max(attempts-1, 0), 3) }

// enrichmentDue is when a queued series may be tried, in unix ms.
const enrichmentDue = `last_attempt_at + (60000 << (2 * attempts))`

// maxAttempts is how many times a lookup may fail for a reason of the series' own
// before it goes to the Inbox.
const maxAttempts = "5"

// GiveUpEnrichment puts a queued series that failed maxAttempts times in the
// Inbox, with why. It is looked up again later like one that had no match, with
// the volume a person chose for it, if any. It does nothing before the last try.
func (s *Store) GiveUpEnrichment(seriesID, why string) error {
	_, err := s.db.Exec(`UPDATE enrichment_state SET failure = ?, attempts = 1,
			status = CASE WHEN candidates IN ('', '[]') THEN 'unmatched' ELSE 'pending_review' END
		WHERE series_id = ? AND status = 'queued' AND attempts >= `+maxAttempts, why, seriesID)
	return err
}

// NextQueuedEnrichment returns an eligible queued row, honoring
// exponential backoff (60s << 2*attempts) and a 5-attempt cap, or else a series
// that is to be asked about again. With onlyRead it passes over series with
// comics whose files are still to be read, as they may say what the series is,
// and ones without comics: a scan saves a series before its comics. What a person
// chose goes first, then what someone is reading, the last read before the others,
// and then what came last: those are the comics they look at.
// Returns nil, nil when nothing is eligible.
func (s *Store) NextQueuedEnrichment(nowMs int64, onlyRead bool) (*EnrichmentState, error) {
	var e EnrichmentState
	err := s.db.QueryRow(`
		SELECT series_id, status, candidates, chosen_volume_id, attempts, last_attempt_at, failure
		FROM enrichment_state
		WHERE (status = 'queued' AND attempts < `+maxAttempts+` AND `+enrichmentDue+` <= ?1
		       OR status = 'unmatched' AND last_attempt_at > 0 AND `+againAt+` <= ?1)
		  AND (NOT ?2 OR chosen_volume_id <> 0 OR EXISTS (
		       SELECT 1 FROM issues WHERE series_id = enrichment_state.series_id) AND NOT EXISTS (
		       SELECT 1 FROM issues i LEFT JOIN issue_file_dates f ON f.issue_id = i.id
		       WHERE i.series_id = enrichment_state.series_id AND `+unreadFile+`))
		ORDER BY status = 'unmatched', chosen_volume_id = 0, attempts, (
			SELECT MAX(COALESCE(p.read_at, CAST(strftime('%s', p.updated_at) AS INTEGER) * 1000))
			FROM reading_progress p JOIN issues i ON i.id = p.comic_id
			WHERE i.series_id = enrichment_state.series_id) DESC, (
			SELECT created_at FROM series WHERE id = enrichment_state.series_id) DESC,
			last_attempt_at, series_id
		LIMIT 1
	`, nowMs, onlyRead).Scan(&e.SeriesID, &e.Status, &e.Candidates, &e.ChosenVolumeID, &e.Attempts, &e.LastAttemptAt, &e.Failure)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) GetEnrichmentState(seriesID string) (*EnrichmentState, error) {
	var e EnrichmentState
	err := s.db.QueryRow(`
		SELECT series_id, status, candidates, chosen_volume_id, attempts, last_attempt_at, failure
		FROM enrichment_state WHERE series_id = ?
	`, seriesID).Scan(&e.SeriesID, &e.Status, &e.Candidates, &e.ChosenVolumeID, &e.Attempts, &e.LastAttemptAt, &e.Failure)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) RecordEnrichmentAttempt(seriesID string, nowMs int64) error {
	res, err := s.db.Exec(`
		UPDATE enrichment_state SET attempts = attempts + 1, last_attempt_at = ?
		WHERE series_id = ?
	`, nowMs, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// outageAttempts is where attempts stop when nobody answered, so the next try is
// never more than about an hour off and the cap that gives a series up isn't
// reached.
const outageAttempts = 3

// ForgiveEnrichmentAttempt is for an attempt that failed for a reason that isn't
// the series' own: no connection, ComicVine down, the key or the hourly limit.
// One that was asked about again is due in an hour, not in weeks.
func (s *Store) ForgiveEnrichmentAttempt(was *EnrichmentState, nowMs int64) error {
	_, err := s.db.Exec(`UPDATE enrichment_state SET attempts = ? WHERE series_id = ? AND status = 'queued' AND attempts > ?`,
		outageAttempts, was.SeriesID, outageAttempts)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE enrichment_state SET attempts = ?, last_attempt_at = ?
		WHERE series_id = ? AND status = 'unmatched' AND last_attempt_at > 0`,
		was.Attempts, max(1, nowMs+(time.Hour-againAfter(was.Attempts)).Milliseconds()), was.SeriesID)
	return err
}

func (s *Store) SetEnrichmentStatus(seriesID, status string) error {
	res, err := s.db.Exec(`UPDATE enrichment_state SET status = ?, failure = '' WHERE series_id = ?`, status, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetEnrichmentCandidates(seriesID, candidatesJSON string) error {
	res, err := s.db.Exec(`
		UPDATE enrichment_state SET status = 'pending_review', candidates = ?, failure = ''
		WHERE series_id = ?
	`, candidatesJSON, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetEnrichmentChosen records a user-confirmed volume and re-queues the
// series so the worker applies it (attempts reset so backoff starts fresh).
func (s *Store) SetEnrichmentChosen(seriesID string, volumeID int) error {
	res, err := s.db.Exec(`
		UPDATE enrichment_state
		SET status = 'queued', chosen_volume_id = ?, attempts = 0, last_attempt_at = 0, failure = ''
		WHERE series_id = ?
	`, volumeID, seriesID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetEnrichmentState records what a person decided about a series: status, and
// the volume they chose (0 for none). It keeps the stored candidates, so an
// undo can offer them again, and makes the row when there isn't one yet.
func (s *Store) SetEnrichmentState(seriesID, status string, volumeID int) error {
	_, err := s.db.Exec(`
		INSERT INTO enrichment_state (series_id, status, chosen_volume_id) VALUES (?, ?, ?)
		ON CONFLICT(series_id) DO UPDATE SET
			status = excluded.status, chosen_volume_id = excluded.chosen_volume_id,
			attempts = 0, last_attempt_at = 0, failure = ''
	`, seriesID, status, volumeID)
	return err
}

// ResetEnrichmentAttempts lets queued series that ran out of attempts try
// again: a new key, or a connection that is back, may answer them. One in the
// Inbox for failing stays there meanwhile.
func (s *Store) ResetEnrichmentAttempts() error {
	if _, err := s.db.Exec(`UPDATE enrichment_state SET last_attempt_at = 1 WHERE status = 'unmatched' AND failure <> ''`); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE enrichment_state SET attempts = 0, last_attempt_at = 0 WHERE status = 'queued' AND attempts > 0`)
	return err
}

// RequeueTypedSeries lets the series be looked up that older versions gave up
// on because someone had typed one of their details. What was typed stays:
// UpsertSeriesEnrichment keeps it.
func (s *Store) RequeueTypedSeries() error {
	_, err := s.db.Exec(`UPDATE enrichment_state SET status = 'queued', attempts = 0, last_attempt_at = 0 WHERE status = 'skipped_manual'`)
	return err
}

// ListIssuesMatchedAlike returns the issues that have the same ComicVine issue
// as another one of their series.
func (s *Store) ListIssuesMatchedAlike() ([]Issue, error) {
	rows, err := s.db.Query(`
		SELECT i.id, i.series_id, i.filename, COALESCE(i.number, ''), COALESCE(i.format, '')
		FROM issue_enrichment e JOIN issues i ON i.id = e.issue_id
		WHERE e.comicvine_issue_id != 0 AND EXISTS (
			SELECT 1 FROM issue_enrichment e2 JOIN issues i2 ON i2.id = e2.issue_id
			WHERE e2.comicvine_issue_id = e.comicvine_issue_id AND i2.series_id = i.series_id AND i2.id != i.id)
		ORDER BY i.series_id, i.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Issue
	for rows.Next() {
		var i Issue
		if err := rows.Scan(&i.ID, &i.SeriesID, &i.Filename, &i.Number, &i.Format); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// ClearIssueMatchDetails is ClearMatchDetails for one issue.
func (s *Store) ClearIssueMatchDetails(issueID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := clearIssueMatchTx(tx, `issue_id = ?`, issueID); err != nil {
		return err
	}
	return tx.Commit()
}

// RequeueEnrichment resets a series for a fresh match (clears chosen volume
// and candidates). The caller should also DeleteSeriesEnrichment.
func (s *Store) RequeueEnrichment(seriesID string) error {
	_, err := s.db.Exec(`
		INSERT INTO enrichment_state (series_id, status) VALUES (?, 'queued')
		ON CONFLICT(series_id) DO UPDATE SET
			status = 'queued', candidates = '[]', chosen_volume_id = 0,
			attempts = 0, last_attempt_at = 0, failure = ''
	`, seriesID)
	return err
}

func (s *Store) CountEnrichmentByStatus() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM enrichment_state GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		counts[status] = n
	}
	return counts, rows.Err()
}

// CountSeriesNotLookedUp is how many series the worker still has to ask
// ComicVine about, those it hasn't queued yet included.
func (s *Store) CountSeriesNotLookedUp() (int, error) {
	var n int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM series se
		LEFT JOIN enrichment_state es ON es.series_id = se.id
		WHERE es.status IS NULL OR es.status = 'queued'
	`).Scan(&n)
	return n, err
}

// EnrichmentProgress counts the series, and those still to be looked up: unlike
// CountSeriesNotLookedUp without the ones given up on, which wait for a restart.
// due is when the first of them may be tried, in unix ms.
func (s *Store) EnrichmentProgress() (total, waiting int, due int64, err error) {
	err = s.db.QueryRow(`
		SELECT (SELECT COUNT(*) FROM series), COUNT(*), COALESCE(MIN(COALESCE(`+enrichmentDue+`, 0)), 0)
		FROM series se LEFT JOIN enrichment_state es ON es.series_id = se.id
		WHERE es.status IS NULL OR es.status = 'queued' AND es.attempts < `+maxAttempts+`
	`).Scan(&total, &waiting, &due)
	return total, waiting, due, err
}

// LookedUp is a series waiting for a person, and what was known of it when it was
// looked up (SetLookedFor), "" when that wasn't noted.
type LookedUp struct {
	EnrichmentState
	LookedFor string
}

// ListLookedUpReview returns the series in the Inbox that the worker put there. The
// ones a person sent back have no last attempt.
func (s *Store) ListLookedUpReview() ([]LookedUp, error) {
	rows, err := s.db.Query(`
		SELECT series_id, status, candidates, chosen_volume_id, attempts, last_attempt_at, looked_for
		FROM enrichment_state WHERE status = 'pending_review' AND last_attempt_at > 0
		ORDER BY last_attempt_at, series_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LookedUp
	for rows.Next() {
		var e LookedUp
		if err := rows.Scan(&e.SeriesID, &e.Status, &e.Candidates, &e.ChosenVolumeID, &e.Attempts, &e.LastAttemptAt, &e.LookedFor); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) SetLookedFor(seriesID, known string) error {
	_, err := s.db.Exec(`UPDATE enrichment_state SET looked_for = ? WHERE series_id = ?`, known, seriesID)
	return err
}

func (s *Store) ListPendingReview() ([]EnrichmentState, error) {
	return s.listEnrichmentStates("pending_review")
}

// ListUnsureEnrichment returns the series a person has to decide on: those
// with several candidates and those ComicVine had nothing for.
func (s *Store) ListUnsureEnrichment() ([]EnrichmentState, error) {
	return s.listEnrichmentStates("pending_review", "unmatched")
}

func (s *Store) listEnrichmentStates(statuses ...string) ([]EnrichmentState, error) {
	args := make([]any, len(statuses))
	for i, st := range statuses {
		args[i] = st
	}
	rows, err := s.db.Query(`
		SELECT series_id, status, candidates, chosen_volume_id, attempts, last_attempt_at, failure
		FROM enrichment_state WHERE status IN (?`+strings.Repeat(",?", len(statuses)-1)+`) AND series_id NOT IN `+hiddenSeries+`
		ORDER BY series_id ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []EnrichmentState
	for rows.Next() {
		var e EnrichmentState
		if err := rows.Scan(&e.SeriesID, &e.Status, &e.Candidates, &e.ChosenVolumeID, &e.Attempts, &e.LastAttemptAt, &e.Failure); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

func (s *Store) UpsertSeriesEnrichment(e SeriesEnrichment) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := upsertSeriesEnrichmentTx(tx, e); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertSeriesEnrichmentTx(tx *sql.Tx, e SeriesEnrichment) (err error) {
	var stored string
	switch err := tx.QueryRow(`SELECT creators FROM series_enrichment WHERE series_id = ?`, e.SeriesID).Scan(&stored); {
	case err == nil:
		typed, err := typedInTx(tx, e.SeriesID)
		if err != nil {
			return err
		}
		if e.Creators, err = mergeCredits(stored, e.Creators, typed); err != nil {
			return err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	_, err = tx.Exec(`
		INSERT INTO series_enrichment
			(series_id, comicvine_volume_id, description, publisher, start_year, creators,
			 genre, gcd_series_id, secondary_source, volume_name, status, enriched_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(series_id) DO UPDATE SET
			comicvine_volume_id = excluded.comicvine_volume_id,
			description = `+keepManual("series_enrichment", "description")+`,
			publisher = `+keepManual("series_enrichment", "publisher")+`,
			start_year = `+keepManual("series_enrichment", "start_year")+`,
			creators = excluded.creators,
			genre = excluded.genre,
			gcd_series_id = excluded.gcd_series_id,
			secondary_source = excluded.secondary_source,
			volume_name = excluded.volume_name,
			status = excluded.status,
			enriched_at = excluded.enriched_at
	`, e.SeriesID, e.VolumeID, e.Description, e.Publisher, e.StartYear, e.Creators,
		e.Genre, e.GCDSeriesID, e.SecondarySource, e.VolumeName, e.Status, e.EnrichedAt)
	return err
}

func (s *Store) GetSeriesEnrichment(seriesID string) (*SeriesEnrichment, error) {
	var e SeriesEnrichment
	err := s.db.QueryRow(`
		SELECT series_id, comicvine_volume_id, description, publisher, start_year, creators,
		       genre, gcd_series_id, secondary_source, volume_name, status, enriched_at
		FROM series_enrichment WHERE series_id = ?
	`, seriesID).Scan(&e.SeriesID, &e.VolumeID, &e.Description, &e.Publisher, &e.StartYear, &e.Creators,
		&e.Genre, &e.GCDSeriesID, &e.SecondarySource, &e.VolumeName, &e.Status, &e.EnrichedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) ListSeriesEnrichmentMap() (map[string]SeriesEnrichment, error) {
	rows, err := s.db.Query(`
		SELECT series_id, comicvine_volume_id, description, publisher, start_year, creators,
		       genre, gcd_series_id, secondary_source, volume_name, status, enriched_at
		FROM series_enrichment
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[string]SeriesEnrichment)
	for rows.Next() {
		var e SeriesEnrichment
		if err := rows.Scan(&e.SeriesID, &e.VolumeID, &e.Description, &e.Publisher, &e.StartYear, &e.Creators,
			&e.Genre, &e.GCDSeriesID, &e.SecondarySource, &e.VolumeName, &e.Status, &e.EnrichedAt); err != nil {
			return nil, err
		}
		m[e.SeriesID] = e
	}
	return m, rows.Err()
}

// DeleteSeriesEnrichment removes the series row and all issue enrichment
// for issues belonging to that series.
func (s *Store) DeleteSeriesEnrichment(seriesID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM series_enrichment WHERE series_id = ?`, seriesID); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		DELETE FROM issue_enrichment
		WHERE issue_id IN (SELECT id FROM issues WHERE series_id = ?)
	`, seriesID); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearMatchDetails removes what a match wrote about a series and its issues,
// and keeps what the user typed in (manual_fields).
func (s *Store) ClearMatchDetails(seriesID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := clearMatchDetailsTx(tx, seriesID); err != nil {
		return err
	}
	return tx.Commit()
}

func clearMatchDetailsTx(tx *sql.Tx, seriesID string) error {
	typed, err := typedInTx(tx, seriesID)
	if err != nil {
		return err
	}
	var creators string
	switch err := tx.QueryRow(`SELECT creators FROM series_enrichment WHERE series_id = ?`, seriesID).Scan(&creators); {
	case err == nil:
		if creators, err = mergeCredits(creators, "[]", typed); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE series_enrichment SET creators = ? WHERE series_id = ?`, creators, seriesID); err != nil {
			return err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	for _, q := range []string{
		`DELETE FROM series_enrichment WHERE series_id = ? AND manual_fields IN ('', '[]')`,
		`UPDATE series_enrichment SET comicvine_volume_id = 0, gcd_series_id = 0, volume_name = '',
			genre = '', secondary_source = '', status = 'manual', ` +
			blankUnlessTyped("series_enrichment", "description", "''") + `, ` +
			blankUnlessTyped("series_enrichment", "publisher", "''") + `, ` +
			blankUnlessTyped("series_enrichment", "start_year", "0") + ` WHERE series_id = ? AND manual_fields NOT IN ('', '[]')`,
	} {
		if _, err := tx.Exec(q, seriesID); err != nil {
			return err
		}
	}
	return clearIssueMatchTx(tx, `issue_id IN (SELECT id FROM issues WHERE series_id = ?)`, seriesID)
}

func blankUnlessTyped(table, col, blank string) string {
	return col + ` = CASE WHEN ` + table + `.manual_fields LIKE '%"` + col + `"%' THEN ` + col + ` ELSE ` + blank + ` END`
}

// clearIssueMatchTx is ClearMatchDetails for the issue_enrichment rows that
// where selects.
func clearIssueMatchTx(tx *sql.Tx, where, id string) error {
	where += ` AND ` + notPicked("issue_enrichment.issue_id")
	for _, q := range []string{
		`DELETE FROM issue_enrichment WHERE ` + where + ` AND manual_fields IN ('', '[]')`,
		`UPDATE issue_enrichment SET comicvine_issue_id = 0, page_count = 0, characters = '[]', creators = '', ` +
			blankUnlessTyped("issue_enrichment", "cover_date", "''") + `, ` +
			blankUnlessTyped("issue_enrichment", "title", "''") + `, ` +
			blankUnlessTyped("issue_enrichment", "summary", "''") + ` WHERE ` + where + ` AND manual_fields NOT IN ('', '[]')`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

// UpsertIssueEnrichment gives a comic the details of a match. What someone typed stays,
// and all of them when someone picked its issue (PickIssue).
func (s *Store) UpsertIssueEnrichment(e IssueEnrichment) error { return upsertIssueEnrichment(s.db, e) }

func upsertIssueEnrichment(db interface {
	Exec(string, ...any) (sql.Result, error)
}, e IssueEnrichment) error {
	characters := e.Characters
	if characters == "" {
		characters = "[]"
	}
	_, err := db.Exec(`
		INSERT INTO issue_enrichment
			(issue_id, comicvine_issue_id, title, summary, cover_date, page_count, characters, creators, enriched_at)
		SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9 WHERE `+notPicked("?1")+`
		ON CONFLICT(issue_id) DO UPDATE SET
			comicvine_issue_id = excluded.comicvine_issue_id,
			title = `+keepManual("issue_enrichment", "title")+`,
			summary = `+keepManual("issue_enrichment", "summary")+`,
			cover_date = `+keepManual("issue_enrichment", "cover_date")+`,
			page_count = excluded.page_count,
			characters = excluded.characters,
			creators = excluded.creators,
			enriched_at = excluded.enriched_at
	`, e.IssueID, e.VineID, e.Title, e.Summary, e.CoverDate, e.PageCount, characters, e.Creators, e.EnrichedAt)
	return err
}

func (s *Store) GetIssueEnrichment(issueID string) (*IssueEnrichment, error) {
	var e IssueEnrichment
	err := s.db.QueryRow(`
		SELECT issue_id, comicvine_issue_id, title, summary, cover_date, page_count, characters, creators, enriched_at
		FROM issue_enrichment WHERE issue_id = ?
	`, issueID).Scan(&e.IssueID, &e.VineID, &e.Title, &e.Summary, &e.CoverDate, &e.PageCount, &e.Characters, &e.Creators, &e.EnrichedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) ListIssueEnrichmentForSeries(seriesID string) (map[string]IssueEnrichment, error) {
	rows, err := s.db.Query(`
		SELECT ie.issue_id, ie.comicvine_issue_id, ie.title, ie.summary, ie.cover_date, ie.page_count, ie.characters, ie.creators, ie.enriched_at
		FROM issue_enrichment ie
		JOIN issues i ON i.id = ie.issue_id
		WHERE i.series_id = ?
	`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[string]IssueEnrichment)
	for rows.Next() {
		var e IssueEnrichment
		if err := rows.Scan(&e.IssueID, &e.VineID, &e.Title, &e.Summary, &e.CoverDate, &e.PageCount, &e.Characters, &e.Creators, &e.EnrichedAt); err != nil {
			return nil, err
		}
		m[e.IssueID] = e
	}
	return m, rows.Err()
}

// OwnedCVIssues returns every matched issue as ComicVine issue ID -> owning
// series ID. Issues with no ComicVine match (comicvine_issue_id = 0) are
// excluded.
func (s *Store) OwnedCVIssues() (map[int64]string, error) {
	rows, err := s.db.Query(`
		SELECT ie.comicvine_issue_id, i.series_id
		FROM issue_enrichment ie
		JOIN issues i ON i.id = ie.issue_id
		WHERE ie.comicvine_issue_id != 0
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]string)
	for rows.Next() {
		var cvID int64
		var seriesID string
		if err := rows.Scan(&cvID, &seriesID); err != nil {
			return nil, err
		}
		out[cvID] = seriesID
	}
	return out, rows.Err()
}

// IssueComicVineID returns an issue's matched ComicVine issue ID. Returns
// ErrNotFound when the issue has no issue_enrichment row, or its
// comicvine_issue_id is still 0 (unmatched) — the /creators/issues endpoint
// treats both the same way (404).
func (s *Store) IssueComicVineID(issueID string) (int64, error) {
	var cvID int64
	err := s.db.QueryRow(`SELECT comicvine_issue_id FROM issue_enrichment WHERE issue_id = ?`, issueID).Scan(&cvID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if cvID == 0 {
		return 0, ErrNotFound
	}
	return cvID, nil
}

// TouchSeries bumps updated_at so delta sync picks the series up.
func (s *Store) TouchSeries(seriesID string) error {
	_, err := s.db.Exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id = ?`, seriesID)
	return err
}

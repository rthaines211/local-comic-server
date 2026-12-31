package store

import (
	"database/sql"
	"errors"
	"time"
)

// A series matched on ComicVine is looked up again when a comic lands in it
// (enrichment.Worker): enrichment_state.refresh_at says when, 0 for not at all.
// ComicVine may not have a comic yet on the day it comes out, so an issue it
// doesn't know is asked about again, refreshTries times in all over two weeks.
const refreshTries = 5

// A series that still comes out is asked about every renewAfter too, because
// ComicVine fills in titles and dates later. renewTries keeps what it lacks for
// an old issue from being asked about more often than that.
const (
	renewAfter = 30 * 24 * time.Hour
	renewTries = refreshTries
)

// refreshMatchTx has a matched series looked up as soon as possible.
func refreshMatchTx(tx *sql.Tx, seriesID string) error {
	_, err := tx.Exec(`UPDATE enrichment_state SET refresh_at = 1, refresh_tries = 0
		WHERE series_id = ? AND status = 'enriched'`, seriesID)
	return err
}

// refreshOldMatches has the matched series that lack an issue's details looked
// up, once each.
func refreshOldMatches(tx *sql.Tx) error {
	_, err := tx.Exec(`UPDATE enrichment_state SET refresh_at = 1, refresh_tries = ?
		WHERE status = 'enriched' AND EXISTS (
			SELECT 1 FROM issues i LEFT JOIN issue_enrichment e ON e.issue_id = i.id
			WHERE i.series_id = enrichment_state.series_id AND i.number <> ''
			  AND COALESCE(e.comicvine_issue_id, 0) = 0)`, refreshTries-1)
	return err
}

// renewRunning has series matched by an older version asked about once, if they
// had an issue less than half a year old at that time.
func renewRunning(db *sql.DB) error {
	_, err := db.Exec(`UPDATE enrichment_state SET refresh_tries = ?1, refresh_at = ?2 + (
			SELECT e.enriched_at FROM series_enrichment e WHERE e.series_id = enrichment_state.series_id)
		WHERE status = 'enriched' AND refresh_at = 0 AND EXISTS (
			SELECT 1 FROM series_enrichment e JOIN issues i ON i.series_id = e.series_id
			JOIN issue_enrichment ie ON ie.issue_id = i.id
			WHERE e.series_id = enrichment_state.series_id AND e.enriched_at > 0
			  AND ie.cover_date > date(e.enriched_at / 1000, 'unixepoch', '-6 months'))`,
		renewTries, renewAfter.Milliseconds())
	return err
}

// RenewMatch says of a series that was just matched whether it still comes out,
// and so is worth asking about again.
func (s *Store) RenewMatch(seriesID string, running bool, now time.Time) error {
	at := int64(0)
	if running {
		at = now.Add(renewAfter).UnixMilli()
	}
	_, err := s.db.Exec(`UPDATE enrichment_state SET refresh_at = ?, refresh_tries = ? WHERE series_id = ?`, at, renewTries, seriesID)
	return err
}

// MatchRefresh is a matched series due to be looked up again.
type MatchRefresh struct {
	SeriesID string
	VolumeID int
	tries    int
}

// MethodOnline is the method of a match with a volume that the matching data file
// doesn't have: ComicVine itself gives its details, now and when a comic comes.
const MethodOnline = "online"

// NextMatchRefresh returns the series that has waited longest, nil when none
// is due. A series the matching data file decides about isn't the worker's.
func (s *Store) NextMatchRefresh(now time.Time) (*MatchRefresh, error) {
	var r MatchRefresh
	err := s.db.QueryRow(`
		SELECT es.series_id, se.comicvine_volume_id, es.refresh_tries
		FROM enrichment_state es JOIN series_enrichment se ON se.series_id = es.series_id
		WHERE es.status = 'enriched' AND es.refresh_at > 0 AND es.refresh_at <= ?
		  AND se.comicvine_volume_id > 0
		  AND NOT EXISTS (SELECT 1 FROM series_match m WHERE m.series_id = es.series_id
		                  AND (m.state = 'confirmed' AND m.method <> '`+MethodOnline+`' OR m.dont_match <> 0))
		ORDER BY es.refresh_at, es.series_id LIMIT 1`, now.UnixMilli()).Scan(&r.SeriesID, &r.VolumeID, &r.tries)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// RequeueBooks has folders of separate books, which have no volume to look up again,
// looked through once more when a comic came to them.
func (s *Store) RequeueBooks(nowMs int64) (int, error) {
	res, err := s.db.Exec(`UPDATE enrichment_state SET status = 'queued', attempts = 0, last_attempt_at = 0, refresh_at = 0
		WHERE status = 'enriched' AND refresh_at > 0 AND refresh_at <= ?
		  AND series_id IN (SELECT series_id FROM series_enrichment WHERE comicvine_volume_id = 0 AND gcd_series_id = 0 AND status = 'auto')`, nowMs)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// askAboutBooks has folders without a match whose comics have no numbers, or are
// books, looked up soon: LCS can now match those one by one.
func askAboutBooks(db *sql.DB) error {
	_, err := db.Exec(`UPDATE enrichment_state SET last_attempt_at = 1
		WHERE status = 'unmatched' AND last_attempt_at > 0 AND NOT EXISTS (
			SELECT 1 FROM issues i WHERE i.series_id = enrichment_state.series_id AND i.number <> '' AND i.format IN ('', 'single'))`)
	return err
}

// MatchRefreshed ends a look-up. missing says that it left issues without
// details, so it's worth another try later, unless this was the last; running
// that the series still comes out.
func (s *Store) MatchRefreshed(r *MatchRefresh, missing, running bool, now time.Time) error {
	at := int64(0)
	if running {
		at = now.Add(renewAfter).UnixMilli()
	}
	if missing && r.tries+1 < refreshTries {
		at = now.AddDate(0, 0, 1<<r.tries).UnixMilli() // 1, 2, 4, 8 days
	}
	_, err := s.db.Exec(`UPDATE enrichment_state SET refresh_at = ?, refresh_tries = ? WHERE series_id = ?`,
		at, r.tries+1, r.SeriesID)
	return err
}

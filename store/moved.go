package store

import (
	"database/sql"
	"strings"
	"time"
)

// A comic's id is its path, so a comic that is renamed or moved has another one.
// The old ids are kept here with what they became: a device that was offline
// sends a page or a list under the old id, and has its download under it.
const movedSchema = `
	CREATE TABLE IF NOT EXISTS moved_ids (
		kind   TEXT NOT NULL,    -- movedComic, movedSeries
		was    TEXT NOT NULL,
		now    TEXT NOT NULL,
		at     INTEGER NOT NULL, -- unix ms
		PRIMARY KEY (kind, was)
	);
	CREATE INDEX IF NOT EXISTS idx_moved_now ON moved_ids(kind, now);
	CREATE INDEX IF NOT EXISTS idx_moved_at ON moved_ids(at);`

const (
	movedComic  = "comic"
	movedSeries = "series"
)

// noteMovedTx notes that was is now called now. What became was before goes
// along. Ids with a colon are the ones that MoveSeries and MoveComics go by way
// of, and nobody outside sees them.
func noteMovedTx(tx *sql.Tx, kind, was, now string) error {
	if was == now {
		return nil
	}
	at := time.Now().UnixMilli()
	if _, err := tx.Exec(`UPDATE moved_ids SET now = ?, at = ? WHERE kind = ? AND now = ?`, now, at, kind, was); err != nil {
		return err
	}
	if !strings.Contains(was, ":") {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO moved_ids (kind, was, now, at) VALUES (?, ?, ?, ?)`, kind, was, now, at); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`DELETE FROM moved_ids WHERE kind = ? AND was = ? AND now = ?`, kind, now, now)
	return err
}

// currentID is what id is called now: id itself, unless nothing in the library
// has it any more and it was moved.
func currentID(q interface {
	QueryRow(string, ...any) *sql.Row
}, kind, id string) string {
	table := "issues"
	if kind == movedSeries {
		table = "series"
	}
	var now string
	err := q.QueryRow(`SELECT now FROM moved_ids WHERE kind = ?1 AND was = ?2
		AND NOT EXISTS (SELECT 1 FROM `+table+` WHERE id = ?2)`, kind, id).Scan(&now)
	if err != nil {
		return id
	}
	return now
}

// CurrentComicID is the id a comic has now, given one it has or had.
func (s *Store) CurrentComicID(id string) string { return currentID(s.db, movedComic, id) }

// CurrentSeriesID is the id a series has now, given one it has or had.
func (s *Store) CurrentSeriesID(id string) string { return currentID(s.db, movedSeries, id) }

// MovedSince lists the ids that changed after since (unix ms), each with what it
// is now.
func (s *Store) MovedSince(since int64) (comics, series map[string]string, err error) {
	comics, series = map[string]string{}, map[string]string{}
	rows, err := s.db.Query(`SELECT kind, was, now FROM moved_ids WHERE at > ?`, since)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, was, now string
		if err := rows.Scan(&kind, &was, &now); err != nil {
			return nil, nil, err
		}
		if kind == movedSeries {
			series[was] = now
		} else {
			comics[was] = now
		}
	}
	return comics, series, rows.Err()
}

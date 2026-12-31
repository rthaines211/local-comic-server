package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrNotFound = errors.New("not found")

// ErrExists says that what would be put back is there already.
var ErrExists = errors.New("already there")

type Progress struct {
	ComicID     string    `json:"comic_id"`
	CurrentPage int       `json:"current_page"`
	TotalPages  int       `json:"total_pages"`
	UpdatedAt   time.Time `json:"updated_at"`
	// ReadAt is the client-supplied content time (unix ms) of this progress
	// state. nil = legacy write (no staleness check). updated_at remains
	// server-receipt time.
	ReadAt *int64 `json:"read_at,omitempty"`
}

var ErrStaleWrite = errors.New("stale progress write")

// ErrImpossiblePlace is a reading place no comic can have. The text is for who
// sent it.
var ErrImpossiblePlace = errors.New("impossible reading place")

// check refuses what no reader can mean. A page past the end is let through: it
// means finished, for a comic that had more pages when the device last saw it.
func (p Progress) check() error {
	switch {
	case p.ComicID == "":
		return fmt.Errorf("%w: no comic_id", ErrImpossiblePlace)
	case p.TotalPages <= 0:
		return fmt.Errorf("%w: total_pages is %d, and a comic has at least one", ErrImpossiblePlace, p.TotalPages)
	case p.CurrentPage < 0:
		return fmt.Errorf("%w: current_page is %d", ErrImpossiblePlace, p.CurrentPage)
	case p.ReadAt != nil && *p.ReadAt < 0:
		return fmt.Errorf("%w: read_at is %d, and it is in milliseconds since 1970", ErrImpossiblePlace, *p.ReadAt)
	}
	return nil
}

// repairPlaces mends the places that got in before they were checked. 0 of 0
// says nothing and showed as finished, so it goes; with chapters, which a device
// gets along with the place, it becomes the start of the comic.
func repairPlaces(db *sql.DB) error {
	for _, q := range []string{
		`DELETE FROM reading_progress WHERE total_pages <= 0 AND current_page <= 0
			AND comic_id NOT IN (SELECT comic_id FROM chapters)`,
		`UPDATE reading_progress SET updated_at = CURRENT_TIMESTAMP, current_page = MAX(current_page, 0),
			total_pages = MAX(total_pages, current_page + 1, 1,
				COALESCE((SELECT MAX(page_num) + 1 FROM chapters c WHERE c.comic_id = reading_progress.comic_id), 1))
			WHERE total_pages <= 0`,
		`UPDATE reading_progress SET updated_at = CURRENT_TIMESTAMP, current_page = 0 WHERE current_page < 0`,
	} {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// placeTime is when a stored reading place was read, in unix ms. One without a
// read_at counts from when it arrived.
const placeTime = `COALESCE(reading_progress.read_at, CAST(strftime('%s', reading_progress.updated_at) AS INTEGER) * 1000)`

// putPlace stores a reading place unless the stored one is newer, or the comic
// was marked unread after it. A place without a read_at always counts as new.
const putPlace = `
	INSERT INTO reading_progress (comic_id, current_page, total_pages, updated_at, read_at)
	SELECT ?1, ?2, ?3, CURRENT_TIMESTAMP, ?4
	WHERE ?4 IS NULL OR NOT EXISTS (SELECT 1 FROM unread_marks WHERE comic_id = ?1 AND at >= ?4)
	ON CONFLICT(comic_id) DO UPDATE SET
		current_page = excluded.current_page,
		total_pages = excluded.total_pages,
		updated_at = CURRENT_TIMESTAMP,
		read_at = excluded.read_at
	WHERE excluded.read_at IS NULL OR excluded.read_at > ` + placeTime + `
`

// unreadSchema keeps when a comic was marked unread, for as long as it is: a page
// that another device saved before that must not bring the old place back.
const unreadSchema = `
	CREATE TABLE IF NOT EXISTS unread_marks (
		comic_id TEXT PRIMARY KEY,
		at       INTEGER NOT NULL -- unix ms
	);`

// putPlaceTx does putPlace and reports whether the place was new enough.
func putPlaceTx(tx *sql.Tx, p Progress) (bool, error) {
	p.ComicID = currentID(tx, movedComic, p.ComicID)
	if err := realPages(tx, &p); err != nil {
		return false, err
	}
	res, err := tx.Exec(putPlace, p.ComicID, p.CurrentPage, p.TotalPages, notAhead(p.ReadAt))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	_, err = tx.Exec(`DELETE FROM unread_marks WHERE comic_id = ?`, p.ComicID)
	return true, err
}

// repairAhead takes back the times from a device whose clock was ahead, stored
// before notAhead: until then nothing newer would count.
func repairAhead(db *sql.DB) error {
	_, err := db.Exec(`UPDATE reading_progress SET read_at = NULL WHERE read_at > ?`, time.Now().UnixMilli())
	return err
}

// realPages gives a comic marked as read its own number of pages. A device that
// never opened it doesn't know that, and says page 1 of 1. A comic that is cut
// off stays at that: see followPagesTx.
func realPages(q interface {
	QueryRow(string, ...any) *sql.Row
}, p *Progress) error {
	if p.CurrentPage != 1 || p.TotalPages != 1 {
		return nil
	}
	var pages int
	err := q.QueryRow(`SELECT pages FROM issue_file_dates WHERE issue_id = ? AND pages > 1 AND problem = ''`, p.ComicID).Scan(&pages)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err == nil {
		p.CurrentPage, p.TotalPages = pages, pages
	}
	return err
}

// notAhead caps a device's time at ours: with its clock a year ahead, nothing
// read in the year after would count as newer.
func notAhead(readAt *int64) *int64 {
	if now := time.Now().UnixMilli(); readAt != nil && *readAt > now {
		return &now
	}
	return readAt
}

// UpsertProgress writes p unless it is stale: when the request carries read_at
// and the stored place isn't older, the write is rejected with ErrStaleWrite
// (study rec 4). Writes without read_at always apply (legacy clients).
func (s *Store) UpsertProgress(p Progress) error {
	if err := p.check(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if ok, err := putPlaceTx(tx, p); err != nil {
		return err
	} else if !ok {
		return ErrStaleWrite
	}
	return tx.Commit()
}

// GetProgressForComics returns progress for every given comic id in one
// batch (chunked at idChunkSize), keyed by comic id. A comic id with no
// progress row is absent from the map — same as GetProgress returning
// ErrNotFound for that id.
func (s *Store) GetProgressForComics(comicIDs []string) (map[string]Progress, error) {
	result := make(map[string]Progress, len(comicIDs))
	for _, chunk := range chunkIDs(comicIDs) {
		args := make([]interface{}, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.Query(
			`SELECT comic_id, current_page, total_pages, updated_at
			 FROM reading_progress WHERE comic_id IN (`+placeholders(len(chunk))+`)`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p Progress
			if err := rows.Scan(&p.ComicID, &p.CurrentPage, &p.TotalPages, &p.UpdatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			result[p.ComicID] = p
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (s *Store) GetProgress(comicID string) (*Progress, error) {
	var p Progress
	err := s.db.QueryRow(`
		SELECT comic_id, current_page, total_pages, updated_at
		FROM reading_progress WHERE comic_id = ?
	`, comicID).Scan(&p.ComicID, &p.CurrentPage, &p.TotalPages, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) ListInProgress() ([]Progress, error) {
	rows, err := s.db.Query(`
		SELECT comic_id, current_page, total_pages, updated_at
		FROM reading_progress
		WHERE current_page < total_pages AND ` + notHiddenComic + `
		ORDER BY updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Progress
	for rows.Next() {
		var p Progress
		if err := rows.Scan(&p.ComicID, &p.CurrentPage, &p.TotalPages, &p.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// BatchUpsertProgress writes marks (read, or a place put back). One that carries
// ReadAt was made then and is skipped when the stored place is newer. One
// without was made just now: it always applies, and is stamped so that an older
// write still waiting on a device can't undo it.
func (s *Store) BatchUpsertProgress(items []Progress) error {
	if len(items) == 0 {
		return nil
	}
	for i, p := range items {
		if err := p.check(); err != nil {
			return fmt.Errorf("item %d: %w", i+1, err)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stamp, err := tx.Prepare(`UPDATE reading_progress SET read_at = ? WHERE comic_id = ?`)
	if err != nil {
		return err
	}
	defer stamp.Close()
	now := time.Now().UnixMilli()
	for _, p := range items {
		p.ComicID = currentID(tx, movedComic, p.ComicID)
		if _, err := putPlaceTx(tx, p); err != nil {
			return err
		}
		if p.ReadAt == nil {
			if _, err := stamp.Exec(now, p.ComicID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// BatchDeleteProgress marks comics unread. With readAt (unix ms), when the
// marks were made, a place read after that stays. A place from before it that
// comes in later is refused.
func (s *Store) BatchDeleteProgress(comicIDs []string, readAt *int64) error {
	if len(comicIDs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`DELETE FROM reading_progress WHERE comic_id = ? AND (? IS NULL OR ` + placeTime + ` <= ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	readAt = notAhead(readAt)
	at := time.Now().UnixMilli()
	if readAt != nil {
		at = *readAt
	}
	for _, id := range comicIDs {
		id = currentID(tx, movedComic, id)
		if _, err := stmt.Exec(id, readAt, readAt); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO unread_marks (comic_id, at)
			SELECT ?1, ?2 WHERE NOT EXISTS (SELECT 1 FROM reading_progress WHERE comic_id = ?1)
			ON CONFLICT(comic_id) DO UPDATE SET at = MAX(at, excluded.at)`, id, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecentFinishedReadings returns the most-recently-updated reading_progress
// rows for issues in seriesID where the comic is finished
// (current_page >= total_pages AND total_pages > 0), ordered newest-first,
// up to limit rows. Returns empty slice (not nil) when there are none.
func (s *Store) RecentFinishedReadings(seriesID string, limit int) ([]Progress, error) {
	rows, err := s.db.Query(`
		SELECT rp.comic_id, rp.current_page, rp.total_pages, rp.updated_at
		FROM reading_progress rp
		WHERE rp.comic_id IN (SELECT id FROM issues WHERE series_id = ?)
		  AND rp.current_page >= rp.total_pages
		  AND rp.total_pages > 0
		ORDER BY rp.updated_at DESC
		LIMIT ?
	`, seriesID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Progress{}
	for rows.Next() {
		var p Progress
		if err := rows.Scan(&p.ComicID, &p.CurrentPage, &p.TotalPages, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// FitPlace moves the reading place of a comic that isn't finished to the last of
// its pages when it is past that: a shorter copy took the comic's place, and a
// reader that opens past the end takes it for finished.
func (s *Store) FitPlace(comicID string, pages int) error {
	_, err := s.db.Exec(`UPDATE reading_progress SET current_page = ?1 - 1, total_pages = ?1, updated_at = CURRENT_TIMESTAMP
		WHERE comic_id = ?2 AND current_page >= ?1 AND current_page < total_pages`, pages, comicID)
	return err
}

// SeriesPlace is a reading place with the series its comic is in, and when it
// was read, in unix ms.
type SeriesPlace struct {
	ComicID, SeriesID       string
	CurrentPage, TotalPages int
	At                      int64
}

// PlacesBySeries returns the reading places of the comics in the library, the
// one read last first.
func (s *Store) PlacesBySeries() ([]SeriesPlace, error) {
	rows, err := s.db.Query(`SELECT comic_id, i.series_id, current_page, total_pages, ` + placeTime + ` AS at
		FROM reading_progress JOIN issues i ON i.id = comic_id WHERE i.series_id NOT IN ` + hiddenSeries + ` ORDER BY at DESC, comic_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeriesPlace
	for rows.Next() {
		var p SeriesPlace
		if err := rows.Scan(&p.ComicID, &p.SeriesID, &p.CurrentPage, &p.TotalPages, &p.At); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

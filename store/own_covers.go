package store

import (
	"database/sql"
	"errors"
	"time"
)

// A cover someone gave a comic or a series from a picture of their own. It is in the
// library and not in the covers folder, whose pictures LCS makes and removes as it
// likes: so it is in backups, and goes along when a comic or folder is renamed. The
// comic's file never changes.
const ownCoversSchema = `
	CREATE TABLE IF NOT EXISTS comic_covers (
		comic_id TEXT PRIMARY KEY,
		picture  BLOB NOT NULL,   -- a JPEG
		at       INTEGER NOT NULL -- unix ms, and each newer than the one before
	);
	CREATE TABLE IF NOT EXISTS series_covers (
		series_id TEXT PRIMARY KEY,
		picture   BLOB NOT NULL,
		at        INTEGER NOT NULL
	);`

// OwnCover is such a picture, and when it was given: another one has another time.
type OwnCover struct {
	Picture []byte
	At      int64
}

// ComicCover returns the cover someone gave a comic, nil for none.
func (s *Store) ComicCover(id string) (*OwnCover, error) {
	return s.ownCover(`SELECT picture, at FROM comic_covers WHERE comic_id = ?`, id)
}

// SeriesCover returns the cover someone gave a series, nil for none.
func (s *Store) SeriesCover(id string) (*OwnCover, error) {
	return s.ownCover(`SELECT picture, at FROM series_covers WHERE series_id = ?`, id)
}

func (s *Store) ownCover(query, id string) (*OwnCover, error) {
	var c OwnCover
	err := s.db.QueryRow(query, id).Scan(&c.Picture, &c.At)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// SetComicCover gives a comic a cover, or with nil takes it away, and returns the one
// before. Devices get the comic's series again.
func (s *Store) SetComicCover(id string, picture []byte) (was *OwnCover, err error) {
	return s.setOwnCover("comic_covers", "comic_id", id, picture, `SELECT series_id FROM issues WHERE id = ?1`)
}

// SetSeriesCover does so for a series.
func (s *Store) SetSeriesCover(id string, picture []byte) (was *OwnCover, err error) {
	return s.setOwnCover("series_covers", "series_id", id, picture, `SELECT id FROM series WHERE id = ?1`)
}

func (s *Store) setOwnCover(table, col, id string, picture []byte, seriesOf string) (*OwnCover, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var series string
	if err := tx.QueryRow(seriesOf, id).Scan(&series); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	var was *OwnCover
	var c OwnCover
	if err := tx.QueryRow(`SELECT picture, at FROM `+table+` WHERE `+col+` = ?`, id).Scan(&c.Picture, &c.At); err == nil {
		was = &c
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if picture == nil {
		_, err = tx.Exec(`DELETE FROM `+table+` WHERE `+col+` = ?`, id)
	} else {
		_, err = tx.Exec(`INSERT OR REPLACE INTO `+table+` (`+col+`, picture, at) VALUES (?, ?, ?)`, id, picture, max(time.Now().UnixMilli(), c.At+1))
	}
	if err != nil {
		return nil, err
	}
	// The series it is shown in too, for an annual.
	if _, err := tx.Exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id = ?1
		OR id IN (SELECT parent_id FROM series_annuals WHERE annual_id = ?1)`, series); err != nil {
		return nil, err
	}
	return was, tx.Commit()
}

// OwnCoversIn maps the comics of a series that have a cover of their own to its time.
func (s *Store) OwnCoversIn(seriesID string) (map[string]int64, error) {
	return s.timesBy(`SELECT comic_id, at FROM comic_covers WHERE comic_id IN (SELECT id FROM issues WHERE series_id = ?)`, seriesID)
}

// SeriesWithOwnCover maps every series that has a cover of its own to its time.
func (s *Store) SeriesWithOwnCover() (map[string]int64, error) {
	return s.timesBy(`SELECT series_id, at FROM series_covers`)
}

func (s *Store) timesBy(query string, args ...any) (map[string]int64, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

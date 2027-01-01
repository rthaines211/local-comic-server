package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// How the owner reads: the direction and the stars they gave a series, the stars
// of a comic, and what a new device starts with. All of it is one reader's and
// says nothing about the comics, so it is apart from the details of a series.
// With more readers each row gets one (docs of the plan: a reader column in the
// key), so nothing else belongs in these tables.
//
// Each value has the time it was given, by the device's clock put right, and the
// later of two wins. changed_at is LCS's own clock, for /sync. 0 stars and no
// direction are rows too: devices have to hear that they were taken away.
const readerSchema = `
	CREATE TABLE IF NOT EXISTS series_reader (
		series_id    TEXT PRIMARY KEY,             -- no foreign key: it stays when a folder is away
		direction    TEXT NOT NULL DEFAULT '',     -- rtl, ltr, '' = as the device is set
		direction_at INTEGER NOT NULL DEFAULT 0,   -- unix ms
		stars        INTEGER NOT NULL DEFAULT 0 CHECK (stars BETWEEN 0 AND 5),
		stars_at     INTEGER NOT NULL DEFAULT 0,
		changed_at   INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS ratings (
		comic_id   TEXT PRIMARY KEY,
		stars      INTEGER NOT NULL CHECK (stars BETWEEN 0 AND 5),
		rated_at   INTEGER NOT NULL,
		changed_at INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS starting_settings (
		one      INTEGER PRIMARY KEY CHECK (one = 1),
		settings TEXT NOT NULL                     -- JSON of a StartingSettings
	);`

// SeriesReader is what the reader said about a series.
type SeriesReader struct {
	SeriesID    string `json:"series_id"`
	Direction   string `json:"direction"`
	DirectionAt int64  `json:"direction_at"`
	Stars       int    `json:"stars"`
	StarsAt     int64  `json:"stars_at"`
}

// Rating is the stars of a comic; 0 takes them away.
type Rating struct {
	ComicID string `json:"comic_id"`
	Stars   int    `json:"stars"`
	RatedAt int64  `json:"rated_at"`
}

const seriesReaderSelect = `SELECT series_id, direction, direction_at, stars, stars_at FROM series_reader `

func scanSeriesReader(row interface{ Scan(...any) error }) (r SeriesReader, err error) {
	err = row.Scan(&r.SeriesID, &r.Direction, &r.DirectionAt, &r.Stars, &r.StarsAt)
	return r, err
}

// SetSeriesReader keeps a direction, stars or both for a series, unless a later
// one is there, and returns what holds now. at is unix ms.
func (s *Store) SetSeriesReader(id string, direction *string, stars *int, at int64) (SeriesReader, error) {
	now := time.Now().UnixMilli()
	at = min(at, now) // a clock that is ahead must not win for days
	tx, err := s.db.Begin()
	if err != nil {
		return SeriesReader{}, err
	}
	defer tx.Rollback()
	id = currentID(tx, movedSeries, id)
	r, err := scanSeriesReader(tx.QueryRow(seriesReaderSelect+`WHERE series_id = ?`, id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	was := r
	r.SeriesID = id
	if direction != nil && at > r.DirectionAt {
		r.Direction, r.DirectionAt = *direction, at
	}
	if stars != nil && at > r.StarsAt {
		r.Stars, r.StarsAt = *stars, at
	}
	if r == was || was.SeriesID == "" && r.DirectionAt == 0 && r.StarsAt == 0 {
		return r, nil
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO series_reader (series_id, direction, direction_at, stars, stars_at, changed_at)
		VALUES (?, ?, ?, ?, ?, ?)`, r.SeriesID, r.Direction, r.DirectionAt, r.Stars, r.StarsAt, now); err != nil {
		return r, err
	}
	return r, tx.Commit()
}

// SeriesReadersSince lists what was said about series after since (unix ms), and
// about those that show again.
func (s *Store) SeriesReadersSince(since int64) ([]SeriesReader, error) {
	rows, err := s.db.Query(seriesReaderSelect+`WHERE series_id NOT IN `+hiddenSeries+`
		AND (changed_at > ?1 OR series_id IN (SELECT id FROM series WHERE shown_again > ?1 / 1000)) ORDER BY series_id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesReader{}
	for rows.Next() {
		r, err := scanSeriesReader(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DirectionFor is the direction given to the series a comic is shown in, "" for
// none.
func (s *Store) DirectionFor(comicID string) (direction string, err error) {
	err = s.db.QueryRow(`SELECT r.direction FROM issues i
		LEFT JOIN series_annuals a ON a.annual_id = i.series_id AND COALESCE(a.parent_id, '') <> ''
		JOIN series_reader r ON r.series_id IN (a.parent_id, i.series_id)
		WHERE i.id = ? AND r.direction <> ''
		ORDER BY r.series_id = a.parent_id DESC LIMIT 1`, comicID).Scan(&direction)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return direction, err
}

// copySeriesReader gives a series what the reader said about another one, where
// nothing was said about it itself.
const copySeriesReader = `INSERT INTO series_reader (series_id, direction, direction_at, stars, stars_at, changed_at)
	SELECT ?1, direction, direction_at, stars, stars_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000 + 999 FROM series_reader WHERE series_id = ?2
	ON CONFLICT(series_id) DO UPDATE SET
		direction    = CASE WHEN series_reader.direction_at = 0 THEN excluded.direction ELSE series_reader.direction END,
		direction_at = CASE WHEN series_reader.direction_at = 0 THEN excluded.direction_at ELSE series_reader.direction_at END,
		stars        = CASE WHEN series_reader.stars_at = 0 THEN excluded.stars ELSE series_reader.stars END,
		stars_at     = CASE WHEN series_reader.stars_at = 0 THEN excluded.stars_at ELSE series_reader.stars_at END,
		changed_at   = excluded.changed_at`

// SetRating keeps a comic's stars. ErrStaleWrite when later ones are there.
func (s *Store) SetRating(r Rating) error {
	now := time.Now().UnixMilli()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO ratings (comic_id, stars, rated_at, changed_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(comic_id) DO UPDATE SET stars = excluded.stars, rated_at = excluded.rated_at, changed_at = excluded.changed_at
		WHERE excluded.rated_at > ratings.rated_at`, currentID(tx, movedComic, r.ComicID), r.Stars, min(r.RatedAt, now), now)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrStaleWrite
	}
	return tx.Commit()
}

// RatingsSince lists the comics that got other stars after since (unix ms), and
// those of series that show again.
func (s *Store) RatingsSince(since int64) ([]Rating, error) {
	rows, err := s.db.Query(`SELECT comic_id, stars, rated_at FROM ratings WHERE `+notHiddenComic+`
		AND (changed_at > ?1 OR comic_id IN (SELECT i.id FROM issues i JOIN series s ON s.id = i.series_id WHERE s.shown_again > ?1 / 1000))
		ORDER BY comic_id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rating{}
	for rows.Next() {
		var r Rating
		if err := rows.Scan(&r.ComicID, &r.Stars, &r.RatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// StartingSettings are what a device that never read from this LCS begins with.
// What isn't chosen is as in DefaultSettings.
type StartingSettings struct {
	ReadingMode      string `json:"reading_mode,omitempty"`
	ReadingDirection string `json:"reading_direction,omitempty"`
	PageFit          string `json:"page_fit,omitempty"`
	PageAnimation    string `json:"page_animation,omitempty"`
	TapZoneLayout    string `json:"tap_zone_layout,omitempty"`
}

func (st StartingSettings) over(rs ReaderSettings) ReaderSettings {
	for _, f := range []struct {
		to   *string
		from string
	}{
		{&rs.ReadingMode, st.ReadingMode}, {&rs.ReadingDirection, st.ReadingDirection}, {&rs.PageFit, st.PageFit},
		{&rs.PageAnimation, st.PageAnimation}, {&rs.TapZoneLayout, st.TapZoneLayout},
	} {
		if f.from != "" {
			*f.to = f.from
		}
	}
	rs.TapZones = rs.TapZoneLayout != "disabled"
	return rs
}

func (s *Store) StartingSettings() (st StartingSettings, err error) {
	var raw string
	err = s.db.QueryRow(`SELECT settings FROM starting_settings`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal([]byte(raw), &st)
}

// SetStartingSettings is for devices that come after this one. Those that were
// here before, and never changed a setting, get the ones they had as their own:
// asker is the one that asks, which may not be in the list yet.
func (s *Store) SetStartingSettings(st StartingSettings, asker string) error {
	devices, err := s.listIDs(`SELECT id FROM devices_seen WHERE id NOT LIKE 'ua:%' AND id NOT IN (SELECT device_id FROM reader_settings)
		UNION SELECT ?1 WHERE ?1 <> '' AND ?1 NOT IN (SELECT device_id FROM reader_settings)`, asker)
	if err != nil {
		return err
	}
	for _, id := range devices {
		had, err := s.GetSettings(id)
		if err != nil {
			return err
		}
		if err := s.UpsertSettings(*had); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT OR REPLACE INTO starting_settings (one, settings) VALUES (1, ?)`, string(raw))
	return err
}

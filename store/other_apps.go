package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"time"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/otherapps"
)

// Reading places from another comic app. They are brought in at once, and as they
// were: with the time of then, so that whatever is read here later counts as
// newer, and stands above them.

// otherAppsSchema keeps what was brought in, for Undo: each place as it was put,
// and the one before.
const otherAppsSchema = `
	CREATE TABLE IF NOT EXISTS place_imports (
		id     INTEGER PRIMARY KEY AUTOINCREMENT,
		app    TEXT NOT NULL,
		at     INTEGER NOT NULL, -- unix ms
		undone INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS place_import_items (
		import_id      INTEGER NOT NULL REFERENCES place_imports(id) ON DELETE CASCADE,
		comic_id       TEXT NOT NULL,
		page           INTEGER NOT NULL,
		pages          INTEGER NOT NULL,
		read_at        INTEGER NOT NULL,
		was_page       INTEGER, -- NULL = there was no place
		was_pages      INTEGER,
		was_read_at    INTEGER,
		was_updated_at TEXT,
		was_unread     INTEGER, -- of unread_marks
		PRIMARY KEY (import_id, comic_id)
	);`

// importsKept is how many of them can be undone.
const importsKept = 20

// ListOurs returns every comic as another app's are compared with them.
func (s *Store) ListOurs() ([]otherapps.Ours, error) {
	rows, err := s.db.Query(`
		SELECT i.id, s.name, COALESCE(se.volume_name, ''), COALESCE(se.start_year, 0), i.number, i.filename, COALESCE(i.format, ''),
			` + issueDate + `, COALESCE(f.size, 0), COALESCE(f.pages, 0), COALESCE(NULLIF(e.comicvine_issue_id, 0), f.vine_issue, 0)
		FROM issues i JOIN series s ON s.id = i.series_id
		LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		LEFT JOIN issue_file_dates f ON f.issue_id = i.id
		LEFT JOIN series_enrichment se ON se.series_id = s.id
		ORDER BY s.name, i.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []otherapps.Ours
	for rows.Next() {
		var o otherapps.Ours
		var series, volume, file, format, date string
		if err := rows.Scan(&o.ID, &series, &volume, &o.StartYear, &o.Number, &file, &format, &date, &o.Size, &o.Pages, &o.VineID); err != nil {
			return nil, err
		}
		if o.Path = filepath.ToSlash(idPath(o.ID)); o.Path == "" {
			o.Path = file
		}
		folder := parse.ParseFolder(series)
		o.Series = []string{series, folder.Series, volume}
		if o.StartYear == 0 {
			o.StartYear = folder.Year
		}
		if len(date) >= 4 {
			o.Year, _ = strconv.Atoi(date[:4])
		}
		o.Annual = parse.IsAnnual(format) || parse.IsAnnual(series) || parse.IsAnnual(file)
		out = append(out, o)
	}
	return out, rows.Err()
}

// HiddenComicIDs is the comics of hidden series.
func (s *Store) HiddenComicIDs() (map[string]bool, error) {
	ids, err := s.listIDs(`SELECT id FROM issues WHERE series_id IN ` + hiddenSeries)
	return setOf(ids), err
}

// Why a place from another app isn't brought in.
type Kept int

const (
	Brought   Kept = iota
	KeptNewer      // LCS's own place is newer, or nobody knows
	KeptAhead      // LCS's own place is as far, or further
)

// OtherPlace is a place from another app, for a comic of LCS.
type OtherPlace struct {
	ComicID string
	Page    int // from 0
	Pages   int // in the other app, 0 when not known
	Read    bool
	At      time.Time // zero when not known
}

// longAgo is when a place was read of which the other app doesn't know it, in
// unix ms: anything else is newer.
const longAgo = 1

func (o OtherPlace) readAt() int64 {
	if o.At.IsZero() {
		return longAgo
	}
	return min(o.At.UnixMilli(), time.Now().UnixMilli())
}

// In is o as LCS has it, for a comic that has pages here, 0 when not known.
func (o OtherPlace) In(pages int) (page, of int) {
	if pages <= 0 {
		pages = max(o.Pages, o.Page+1, 1)
	}
	if o.Read {
		return pages, pages
	}
	return min(max(o.Page, 0), pages-1), pages
}

type placeRow struct {
	page, pages    sql.NullInt64
	readAt, unread sql.NullInt64
	at             sql.NullInt64 // placeTime
	updated        sql.NullString
	has            int
}

func placeNow(q interface {
	QueryRow(string, ...any) *sql.Row
}, comic string) (r placeRow, err error) {
	err = q.QueryRow(`SELECT current_page, total_pages, read_at, `+placeTime+`, CAST(updated_at AS TEXT) FROM reading_progress WHERE comic_id = ?`, comic).
		Scan(&r.page, &r.pages, &r.readAt, &r.at, &r.updated)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	err = q.QueryRow(`SELECT at FROM unread_marks WHERE comic_id = ?`, comic).Scan(&r.unread)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	err = q.QueryRow(`SELECT COALESCE(pages, 0) FROM issue_file_dates WHERE issue_id = ?`, comic).Scan(&r.has)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	return r, nil
}

// decide says whether o goes in the place of r.
func (r placeRow) decide(o OtherPlace) Kept {
	at := o.readAt()
	if r.unread.Valid && r.unread.Int64 >= at {
		return KeptNewer
	}
	if !r.page.Valid {
		return Brought
	}
	if page, _ := o.In(r.has); r.page.Int64 >= r.pages.Int64 || !o.Read && int64(page) <= r.page.Int64 {
		return KeptAhead
	}
	if r.at.Int64 >= at {
		return KeptNewer
	}
	return Brought
}

// WasPlace is LCS's own place in a comic, 0 of 0 for none.
type WasPlace struct{ Page, Pages int }

// CheckOtherPlaces says of each place what PutOtherPlaces would do now, and what
// LCS's own is. It changes nothing.
func (s *Store) CheckOtherPlaces(places []OtherPlace) ([]Kept, []WasPlace, error) {
	kept, was := make([]Kept, len(places)), make([]WasPlace, len(places))
	tx, err := s.db.Begin() // one look at all of them
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	for i, o := range places {
		r, err := placeNow(tx, o.ComicID)
		if err != nil {
			return nil, nil, err
		}
		kept[i], was[i] = r.decide(o), WasPlace{int(r.page.Int64), int(r.pages.Int64)}
	}
	return kept, was, nil
}

// PutOtherPlaces brings in the places from app that are newer than LCS's own and
// further, all or none. It returns how many that were, and the id to undo it by, 0
// when there were none.
func (s *Store) PutOtherPlaces(app string, places []OtherPlace) (id int64, brought int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO place_imports (app, at) VALUES (?, ?)`, app, time.Now().UnixMilli())
	if err != nil {
		return 0, 0, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, 0, err
	}
	for _, o := range places {
		o.ComicID = currentID(tx, movedComic, o.ComicID)
		r, err := placeNow(tx, o.ComicID)
		if err != nil {
			return 0, 0, err
		}
		if r.decide(o) != Brought {
			continue
		}
		page, of := o.In(r.has)
		at := o.readAt()
		if _, err := tx.Exec(`INSERT INTO place_import_items (import_id, comic_id, page, pages, read_at, was_page, was_pages, was_read_at, was_updated_at, was_unread)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, o.ComicID, page, of, at, r.page, r.pages, r.readAt, r.updated, r.unread); err != nil {
			return 0, 0, err
		}
		// updated_at is what apps sort by, so it is the time of then, and sent_at
		// gives the place to devices that have synced since.
		if _, err := tx.Exec(`INSERT INTO reading_progress (comic_id, current_page, total_pages, updated_at, read_at, sent_at)
			VALUES (?1, ?2, ?3, strftime('%Y-%m-%d %H:%M:%S', ?4 / 1000, 'unixepoch'), ?4, CAST(strftime('%s', 'now') AS INTEGER))
			ON CONFLICT(comic_id) DO UPDATE SET current_page = excluded.current_page, total_pages = excluded.total_pages,
				updated_at = excluded.updated_at, read_at = excluded.read_at, sent_at = excluded.sent_at`, o.ComicID, page, of, at); err != nil {
			return 0, 0, err
		}
		if _, err := tx.Exec(`DELETE FROM unread_marks WHERE comic_id = ?`, o.ComicID); err != nil {
			return 0, 0, err
		}
		brought++
	}
	if brought == 0 {
		return 0, 0, nil
	}
	if _, err := tx.Exec(`DELETE FROM place_imports WHERE id <= ?`, id-importsKept); err != nil {
		return 0, 0, err
	}
	return id, brought, tx.Commit()
}

// PlaceImport is one time that places were brought in.
type PlaceImport struct {
	ID     int64  `json:"id"`
	App    string `json:"app"`
	At     int64  `json:"at"` // unix ms
	Comics int    `json:"comics"`
	Undone bool   `json:"undone"`
}

// ListPlaceImports returns them, newest first.
func (s *Store) ListPlaceImports() ([]PlaceImport, error) {
	rows, err := s.db.Query(`SELECT id, app, at, undone <> 0, (SELECT COUNT(*) FROM place_import_items WHERE import_id = id)
		FROM place_imports ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlaceImport{}
	for rows.Next() {
		var p PlaceImport
		if err := rows.Scan(&p.ID, &p.App, &p.At, &p.Undone, &p.Comics); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UndoPlaceImport puts back the places from before, but for comics that were read
// or marked since. It returns how many it put back and how many it left.
func (s *Store) UndoPlaceImport(id int64) (back, left int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE place_imports SET undone = 1 WHERE id = ? AND undone = 0`, id)
	if err != nil {
		return 0, 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return 0, 0, errors.Join(err, ErrNotFound)
	}
	var all int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM place_import_items WHERE import_id = ?`, id).Scan(&all); err != nil {
		return 0, 0, err
	}
	const ours = `SELECT i.comic_id FROM place_import_items i JOIN reading_progress p ON p.comic_id = i.comic_id
		AND p.current_page = i.page AND p.total_pages = i.pages AND p.read_at = i.read_at WHERE i.import_id = ?1`
	if _, err := tx.Exec(`INSERT OR REPLACE INTO unread_marks (comic_id, at)
		SELECT comic_id, was_unread FROM place_import_items WHERE import_id = ?1 AND was_unread IS NOT NULL AND comic_id IN (`+ours+`)`, id); err != nil {
		return 0, 0, err
	}
	gone, err := tx.Exec(`DELETE FROM reading_progress WHERE comic_id IN (
		SELECT comic_id FROM place_import_items WHERE import_id = ?1 AND was_page IS NULL AND comic_id IN (`+ours+`))`, id)
	if err != nil {
		return 0, 0, err
	}
	n, err := gone.RowsAffected()
	if err != nil {
		return 0, 0, err
	}
	put, err := tx.Exec(`UPDATE reading_progress SET current_page = i.was_page, total_pages = i.was_pages, read_at = i.was_read_at,
			updated_at = i.was_updated_at, sent_at = CAST(strftime('%s', 'now') AS INTEGER)
		FROM place_import_items i WHERE i.import_id = ?1 AND i.was_page IS NOT NULL AND i.comic_id = reading_progress.comic_id
			AND reading_progress.comic_id IN (`+ours+`)`, id)
	if err != nil {
		return 0, 0, err
	}
	m, err := put.RowsAffected()
	if err != nil {
		return 0, 0, err
	}
	back = int(n + m)
	return back, all - back, tx.Commit()
}

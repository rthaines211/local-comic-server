package store

import (
	"database/sql"
	"errors"
	"slices"
	"time"
)

// pageTables lists every table that stores a page index, with its column and
// its write-time column (unix: integer seconds; else CURRENT_TIMESTAMP text).
var pageTables = []struct {
	table, col, tcol string
	unix             bool
}{
	{"bookmarks", "page_num", "created_at", false},
	{"chapters", "page_num", "created_at", false},
	{"page_flags", "page", "flagged_at", true},
}

// PageDataComicIDs returns every comic id that has a stored page number.
func (s *Store) PageDataComicIDs() ([]string, error) {
	rows, err := s.db.Query(`
		SELECT comic_id FROM reading_progress
		UNION SELECT comic_id FROM bookmarks
		UNION SELECT comic_id FROM chapters
		UNION SELECT comic_id FROM page_flags`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// PageMove is one change of page numbers: Map[old] = new for what was stored
// before Before and after the change that came ahead of it. A negative Map[old]
// is a page that is gone; what was stored for it goes to page -1-Map[old],
// unless that page has its own. Values outside 0..len(Map)-1 are left alone, and
// so is everything when Map is nil.
type PageMove struct {
	Before time.Time
	Map    []int
}

// RemapPages is MovePages for a single change.
func (s *Store) RemapPages(comicID string, m []int, before time.Time, doneKey string) error {
	return s.MovePages(comicID, []PageMove{{before, m}}, doneKey)
}

// MovePages moves a comic's stored page numbers to where the pages are now, in
// one transaction. moves are the changes there have been, the earliest first,
// each with the way from its numbering to today's. Finished stays finished, and
// rows written since the last change are skipped; remapped progress gets a fresh
// updated_at so /sync sends it. doneKeys are recorded in migrations in the same
// transaction; a comic with the last of them is skipped, so a retried pass never
// remaps a comic twice.
func (s *Store) MovePages(comicID string, moves []PageMove, doneKeys ...string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var done int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM migrations WHERE name=?`, doneKeys[len(doneKeys)-1]).Scan(&done); err != nil || done > 0 {
		return err
	}
	for i, mv := range moves {
		if mv.Map == nil {
			continue
		}
		after := ""
		if i > 0 {
			after = sqlTime(moves[i-1].Before)
		}
		var cur, total int
		err = tx.QueryRow(`SELECT current_page, total_pages FROM reading_progress WHERE comic_id=? AND updated_at >= ? AND updated_at < ?`,
			comicID, after, sqlTime(mv.Before)).Scan(&cur, &total)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if newCur, newTotal := remapProgress(mv.Map, cur, total); newCur != cur || newTotal != total {
			if _, err := tx.Exec(`UPDATE reading_progress SET current_page=?, total_pages=?, updated_at=CURRENT_TIMESTAMP WHERE comic_id=?`,
				newCur, newTotal, comicID); err != nil {
				return err
			}
		}
		break // it has one row, which now has a new time
	}

	if err := movePageRowsTx(tx, comicID, moves); err != nil {
		return err
	}
	for _, key := range doneKeys {
		if _, err := tx.Exec(`INSERT INTO migrations (name, done_at) VALUES (?, ?)`, key, time.Now().Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// movePageRowsTx does what MovePages says for everything but the reading place.
func movePageRowsTx(tx *sql.Tx, comicID string, moves []PageMove) error {
	// Devices get the bookmarks of this comic again.
	if _, err := tx.Exec(`UPDATE bookmarks SET changed_at = ? WHERE comic_id = ?`, time.Now().UnixMilli(), comicID); err != nil {
		return err
	}
	for _, t := range pageTables {
		type row struct{ id, v int64 }
		var moved, gone []row
		for i, mv := range moves {
			if mv.Map == nil {
				continue
			}
			var before, after any = sqlTime(mv.Before), ""
			if i > 0 {
				after = sqlTime(moves[i-1].Before)
			}
			if t.unix {
				before, after = mv.Before.Unix(), int64(0)
				if i > 0 {
					after = moves[i-1].Before.Unix()
				}
			}
			q := `SELECT rowid, ` + t.col + ` FROM ` + t.table + ` WHERE comic_id=? AND (` + t.tcol + ` >= ? AND ` + t.tcol + ` < ?`
			if i == 0 {
				q += ` OR ` + t.tcol + ` IS NULL`
			}
			rows, err := tx.Query(q+`)`, comicID, after, before)
			if err != nil {
				return err
			}
			for rows.Next() {
				var r row
				if err := rows.Scan(&r.id, &r.v); err != nil {
					rows.Close()
					return err
				}
				switch {
				case r.v < 0 || r.v >= int64(len(mv.Map)):
				case mv.Map[r.v] < 0:
					gone = append(gone, row{r.id, int64(mv.Map[r.v])})
				default:
					moved = append(moved, row{r.id, int64(-1 - mv.Map[r.v])})
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		// Two phases so a permutation never trips UNIQUE(comic_id, page):
		// park each new value as -1-new, then flip all parked values back.
		// Pages that still exist go first, so they keep what is theirs; a row
		// whose page is taken already is dropped.
		for _, r := range append(moved, gone...) {
			res, err := tx.Exec(`UPDATE OR IGNORE `+t.table+` SET `+t.col+`=? WHERE rowid=?`, r.v, r.id)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil {
				return err
			} else if n == 0 {
				if _, err := tx.Exec(`DELETE FROM `+t.table+` WHERE rowid=?`, r.id); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(`UPDATE OR IGNORE `+t.table+` SET `+t.col+`=-1-`+t.col+` WHERE comic_id=? AND `+t.col+`<0`, comicID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM `+t.table+` WHERE comic_id=? AND `+t.col+`<0`, comicID); err != nil {
			return err
		}
	}
	return nil
}

// sqlTime is t as CURRENT_TIMESTAMP writes it.
func sqlTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") }

// remapProgress is where progress goes under m (see RemapPages).
func remapProgress(m []int, cur, total int) (int, int) {
	pages := 0
	for _, v := range m {
		if v >= 0 {
			pages++
		}
	}
	if cur < 0 {
		return cur, total
	}
	if pages == len(m) { // only the order changed
		if cur < len(m)-1 {
			cur = m[cur]
			if total == len(m) { // pages came in between
				total = slices.Max(m) + 1
			}
		}
		return cur, total
	}
	newTotal := total
	if total == len(m) { // else the count came from the comic's own details
		newTotal = max(pages, slices.Max(m)+1) // more when others came in between
	}
	switch {
	case total > 0 && cur >= total-1: // finished
		return newTotal - 1 + min(cur-(total-1), 1), newTotal
	case cur >= len(m):
		return cur, newTotal
	case m[cur] < 0:
		return -1 - m[cur], newTotal
	}
	return m[cur], newTotal
}

// MigrationStart returns when the named migration first started, recording
// now on its first call, so retries on later starts share one cutover.
func (s *Store) MigrationStart(name string) (time.Time, error) {
	key := name + ":start"
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO migrations (name, done_at) VALUES (?, ?)`, key, time.Now().Unix()); err != nil {
		return time.Time{}, err
	}
	var at int64
	err := s.db.QueryRow(`SELECT done_at FROM migrations WHERE name=?`, key).Scan(&at)
	return time.Unix(at, 0), err
}

// MigrationDone reports whether the named one-time migration has finished.
func (s *Store) MigrationDone(name string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM migrations WHERE name=?`, name).Scan(&n)
	return n > 0, err
}

// MarkMigrationDone records that the named one-time migration has finished.
func (s *Store) MarkMigrationDone(name string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO migrations (name, done_at) VALUES (?, ?)`, name, time.Now().Unix())
	return err
}

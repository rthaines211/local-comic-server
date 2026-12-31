package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// PartialPages is what a comic that was cut off had when it was looked at last:
// the names of its pages, in their order. Reading places are pages of that copy
// until a whole one comes in its place.
type PartialPages struct {
	FileStamp
	Names []string
}

// PartialPages returns what is kept for a comic, with no names for one that
// wasn't incomplete.
func (s *Store) PartialPages(id string) (p PartialPages, err error) {
	return partialPages(s.db, id)
}

func partialPages(q interface {
	QueryRow(string, ...any) *sql.Row
}, id string) (p PartialPages, err error) {
	var data string
	err = q.QueryRow(`SELECT partial_pages FROM issue_file_dates WHERE issue_id = ? AND partial_pages <> ''`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(data), &p)
	}
	return p, err
}

// SetPartialPages notes the pages of a comic whose file is another one than when
// PartialPages gave was, and takes what is stored about its pages along: each
// goes with its page's name. Someone who had read all there was goes on at the
// first page that is new. incomplete says that this copy was cut off as well.
func (s *Store) SetPartialPages(id string, was, now PartialPages, incomplete bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	is, err := partialPages(tx, id)
	if err != nil {
		return err
	}
	if is.FileStamp != was.FileStamp {
		return nil // someone else was faster
	}
	if len(was.Names) > 0 {
		if err := followPagesTx(tx, id, was.Names, now.Names); err != nil {
			return err
		}
	}
	data := []byte{}
	if incomplete {
		if data, err = json.Marshal(now); err != nil {
			return err
		}
	}
	// A comic that isn't in the library has no row, and gets none.
	if _, err := tx.Exec(`INSERT INTO issue_file_dates (issue_id, partial_pages) SELECT id, ? FROM issues WHERE id = ?
		ON CONFLICT(issue_id) DO UPDATE SET partial_pages = excluded.partial_pages`, string(data), id); err != nil {
		return err
	}
	return tx.Commit()
}

func followPagesTx(tx *sql.Tx, id string, was, now []string) error {
	to, next := pagesByName(was, now)
	var cur, total int
	err := tx.QueryRow(`SELECT current_page, total_pages FROM reading_progress WHERE comic_id = ?`, id).Scan(&cur, &total)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// Another total isn't from the copy that was cut off, but from a whole one
	// before it, or from someone who only marked the comic as read.
	if err == nil && total == len(was) && cur >= 0 {
		switch {
		case cur >= total:
			cur = next
		case to[cur] < 0:
			cur = -1 - to[cur]
		default:
			cur = to[cur]
		}
		if _, err := tx.Exec(`UPDATE reading_progress SET current_page = ?, total_pages = ?, updated_at = CURRENT_TIMESTAMP WHERE comic_id = ?`,
			cur, len(now), id); err != nil {
			return err
		}
	}
	return movePageRowsTx(tx, id, []PageMove{{time.Now().Add(24 * time.Hour), to}})
}

// pagesByName returns where each page of was is in now, as in PageMove.Map, and
// next, the first page that wasn't in was (len(now) when there is none). A copy
// with other names has its pages at the same places.
func pagesByName(was, now []string) (to []int, next int) {
	at := map[string][]int{}
	for i, name := range now {
		at[name] = append(at[name], i)
	}
	to = make([]int, len(was))
	had := make([]bool, len(now))
	found, last := 0, 0
	for i, name := range was {
		if places := at[name]; len(places) > 0 {
			to[i], at[name] = places[0], places[1:]
			had[to[i]], last = true, to[i]
			found++
		} else {
			to[i] = -1 - last
		}
	}
	if found*2 < len(was) {
		clear(had)
		for i := range to {
			if to[i] = i; i < len(now) {
				had[i] = true
			} else {
				to[i] = -1 - max(len(now)-1, 0)
			}
		}
	}
	for next < len(now) && had[next] {
		next++
	}
	return to, next
}

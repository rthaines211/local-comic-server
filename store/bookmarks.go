package store

import (
	"database/sql"
	"errors"
	"time"
)

// Bookmarks are the same on every device. Each is added or removed at a time, and
// of two changes the later one counts, whichever arrives first. A removed one
// stays as a row (gone = 1), because an older SpinRack sends all it has with every
// page, and would bring it back.
type Bookmark struct {
	ID        int       `json:"id"`
	ComicID   string    `json:"comic_id"`
	PageNum   int       `json:"page_num"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

// BookmarkChange is a bookmark that was added, noted or removed.
type BookmarkChange struct {
	ComicID string
	PageNum int
	Note    string
	Gone    bool
	At      int64 // when, unix ms; 0 = now
}

// bookmarkTime is when a stored bookmark last changed, unix ms.
const bookmarkTime = `COALESCE(NULLIF(bookmarks.at, 0), CAST(strftime('%s', bookmarks.created_at) AS INTEGER) * 1000)`

func (s *Store) AddBookmark(b Bookmark) error {
	return s.ChangeBookmarks("", []BookmarkChange{{ComicID: b.ComicID, PageNum: b.PageNum, Note: b.Note}})
}

func (s *Store) DeleteBookmark(comicID string, pageNum int) error {
	return s.ChangeBookmarks("", []BookmarkChange{{ComicID: comicID, PageNum: pageNum, Gone: true}})
}

// ChangeBookmarks applies what a device changed, unless something newer is known.
func (s *Store) ChangeBookmarks(device string, list []BookmarkChange) error {
	if len(list) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range list {
		c.ComicID = currentID(tx, movedComic, c.ComicID)
		if err := changeBookmarkTx(tx, device, c); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func changeBookmarkTx(tx *sql.Tx, device string, c BookmarkChange) error {
	now := time.Now().UnixMilli()
	if c.At <= 0 || c.At > now {
		c.At = now
	}
	var id, at int64
	var note, by string
	var gone bool
	err := tx.QueryRow(`SELECT id, `+bookmarkTime+`, COALESCE(note, ''), gone, sent_by FROM bookmarks WHERE comic_id = ? AND page_num = ?`,
		c.ComicID, c.PageNum).Scan(&id, &at, &note, &gone, &by)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// A removal is noted too: the bookmark can still be on its way.
		_, err = tx.Exec(`INSERT INTO bookmarks (comic_id, page_num, note, created_at, at, changed_at, gone, sent_by)
			VALUES (?, ?, ?, CURRENT_TIMESTAMP, ?, ?, ?, ?)`, c.ComicID, c.PageNum, c.Note, c.At, now, c.Gone, device)
	case err != nil:
	case c.At < at || gone == c.Gone && (gone || note == c.Note):
		if by == "" && device != "" && !c.Gone && !gone {
			_, err = tx.Exec(`UPDATE bookmarks SET sent_by = ? WHERE id = ?`, device, id)
		}
	default:
		_, err = tx.Exec(`UPDATE bookmarks SET note = ?, created_at = CURRENT_TIMESTAMP, at = ?, changed_at = ?, gone = ?, sent_by = ? WHERE id = ?`,
			c.Note, c.At, now, c.Gone, device, id)
	}
	return err
}

// TakeBookmarks takes the bookmarks that came with a reading place, all that the
// device has in this comic. SpinRack before 1.4 says in no other way that one was
// removed: one that this device sent before and isn't there now. With none at all
// it says nothing, because a page sent later comes without them. late is a place
// that was too old, whose list is too.
func (s *Store) TakeBookmarks(device, comicID string, list []BookmarkChange, late bool) error {
	if len(list) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	comicID = currentID(tx, movedComic, comicID)
	has := map[int]bool{}
	for _, c := range list {
		c.ComicID = comicID
		has[c.PageNum] = true
		if err := changeBookmarkTx(tx, device, c); err != nil {
			return err
		}
	}
	if device != "" && !late {
		rows, err := tx.Query(`SELECT page_num FROM bookmarks WHERE comic_id = ? AND sent_by = ? AND gone = 0`, comicID, device)
		if err != nil {
			return err
		}
		var gone []int
		for rows.Next() {
			var page int
			if err := rows.Scan(&page); err != nil {
				rows.Close()
				return err
			}
			if !has[page] {
				gone = append(gone, page)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, page := range gone {
			if err := changeBookmarkTx(tx, device, BookmarkChange{ComicID: comicID, PageNum: page, Gone: true}); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) ListBookmarks(comicID string) ([]Bookmark, error) {
	return s.bookmarks(`comic_id = ? AND gone = 0`, comicID)
}

// BookmarksSince gives all the bookmarks of each comic in which one was added or
// removed after since (unix ms); 0 = of every comic. One without any left is
// there with an empty list.
func (s *Store) BookmarksSince(since int64) (map[string][]Bookmark, error) {
	ids, err := s.listIDs(`SELECT DISTINCT comic_id FROM bookmarks WHERE ?1 <= 0 OR changed_at > ?1`, since)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]Bookmark, len(ids))
	for _, id := range ids {
		out[id] = []Bookmark{}
	}
	if len(ids) == 0 {
		return out, nil
	}
	list, err := s.bookmarks(`gone = 0 AND comic_id IN (SELECT comic_id FROM bookmarks WHERE ?1 <= 0 OR changed_at > ?1)`, since)
	for _, b := range list {
		out[b.ComicID] = append(out[b.ComicID], b)
	}
	return out, err
}

func (s *Store) bookmarks(where string, args ...any) ([]Bookmark, error) {
	rows, err := s.db.Query(`SELECT id, comic_id, page_num, COALESCE(note, ''), `+bookmarkTime+`
		FROM bookmarks WHERE `+where+` ORDER BY comic_id, page_num`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Bookmark
	for rows.Next() {
		var b Bookmark
		var at int64
		if err := rows.Scan(&b.ID, &b.ComicID, &b.PageNum, &b.Note, &at); err != nil {
			return nil, err
		}
		b.CreatedAt = time.UnixMilli(at).UTC()
		list = append(list, b)
	}
	return list, rows.Err()
}

package store

import (
	"cmp"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// HistoryComic is a comic that was read or begun. One that left the library since
// has only its File, and its folder's name as Series.
type HistoryComic struct {
	ComicID, SeriesID, Series, Number, Title, File string

	Page, Pages int       // where the reader is, 0 of 0 when the place was cleared
	LastRead    time.Time // zero when not known
	Opened      int       // sessions
	PagesRead   int       // in them
	DurationS   int
	position    int
}

// Finished reports whether the comic was read to its end.
func (c *HistoryComic) Finished() bool { return c.Pages > 0 && c.Page >= c.Pages }

// HistorySession is a time that a comic was read.
type HistorySession struct {
	ReadingSession
	Comic *HistoryComic
}

// History returns every session, newest first, and every comic that has one or a
// reading place, by series. Hidden series are left out: left is how many comics.
func (s *Store) History() (sessions []HistorySession, comics []*HistoryComic, left int, err error) {
	hidden, err := s.HiddenSeriesIDs()
	if err != nil {
		return nil, nil, 0, err
	}
	byID, gone := map[string]*HistoryComic{}, map[string]bool{}
	comic := func(id string) *HistoryComic {
		c := byID[id]
		if c == nil {
			file := filepath.ToSlash(idPath(id))
			c = &HistoryComic{ComicID: id, File: path.Base(file)}
			if dir := path.Base(path.Dir(file)); dir != "." && dir != "/" {
				c.Series = dir
			}
			byID[id] = c
		}
		return c
	}
	rows, err := s.db.Query(`
		SELECT i.id, s.id, s.name, i.number, i.position, i.filename, ` + issueTitle + `
		FROM issues i JOIN series s ON s.id = i.series_id
		LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		LEFT JOIN issue_file_dates f ON f.issue_id = i.id
		WHERE i.id IN (SELECT comic_id FROM reading_progress UNION SELECT comic_id FROM reading_sessions)`)
	if err != nil {
		return nil, nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var c HistoryComic
		if err := rows.Scan(&c.ComicID, &c.SeriesID, &c.Series, &c.Number, &c.position, &c.File, &c.Title); err != nil {
			return nil, nil, 0, err
		}
		if hidden[c.SeriesID] {
			gone[c.ComicID] = true
			continue
		}
		byID[c.ComicID] = &c
	}
	if err := rows.Err(); err != nil {
		return nil, nil, 0, err
	}

	places, err := s.db.Query(`SELECT comic_id, current_page, total_pages, ` + placeTime + ` FROM reading_progress`)
	if err != nil {
		return nil, nil, 0, err
	}
	defer places.Close()
	for places.Next() {
		var id string
		var page, pages int
		var at int64
		if err := places.Scan(&id, &page, &pages, &at); err != nil {
			return nil, nil, 0, err
		}
		if gone[id] {
			continue
		}
		c := comic(id)
		c.Page, c.Pages, c.LastRead = page, pages, time.UnixMilli(at)
	}
	if err := places.Err(); err != nil {
		return nil, nil, 0, err
	}

	read, err := s.db.Query(`SELECT id, comic_id, COALESCE(series_id, ''), started_at, ended_at, pages_read, duration_s
		FROM reading_sessions ORDER BY started_at DESC, id DESC`)
	if err != nil {
		return nil, nil, 0, err
	}
	defer read.Close()
	for read.Next() {
		var h HistorySession
		if err := read.Scan(&h.ID, &h.ComicID, &h.SeriesID, &h.StartedAt, &h.EndedAt, &h.PagesRead, &h.DurationS); err != nil {
			return nil, nil, 0, err
		}
		if gone[h.ComicID] || hidden[h.SeriesID] {
			gone[h.ComicID] = true
			continue
		}
		h.Comic = comic(h.ComicID)
		h.Comic.Opened++
		h.Comic.PagesRead += h.PagesRead
		h.Comic.DurationS += h.DurationS
		if h.EndedAt.After(h.Comic.LastRead) {
			h.Comic.LastRead = h.EndedAt
		}
		sessions = append(sessions, h)
	}
	if err := read.Err(); err != nil {
		return nil, nil, 0, err
	}

	for _, c := range byID {
		comics = append(comics, c)
	}
	slices.SortFunc(comics, func(a, b *HistoryComic) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Series), strings.ToLower(b.Series)), strings.Compare(a.SeriesID, b.SeriesID),
			cmp.Compare(a.position, b.position), strings.Compare(a.File, b.File), strings.Compare(a.ComicID, b.ComicID))
	})
	return sessions, comics, len(gone), nil
}

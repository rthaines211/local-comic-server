package store

import (
	"path/filepath"
	"time"

	"github.com/rthaines211/gutter-server/match/parse"
)

// What a scan found inside files whose names don't say whether they are comics,
// or which of two is the better one, so that it looks once.
const looksSchema = `
	CREATE TABLE IF NOT EXISTS file_looks (
		path     TEXT PRIMARY KEY,
		size     INTEGER NOT NULL,
		mtime    INTEGER NOT NULL,
		rules    INTEGER NOT NULL,
		left_out INTEGER NOT NULL,
		pages    INTEGER NOT NULL
	);`

// lookRules is the version of the rules: with another, every file is looked into
// again.
const lookRules = 2

// FileLook is what a scan found inside a file.
type FileLook struct {
	Stamp FileStamp
	// LeftOut: it is no comic, and isn't listed.
	LeftOut bool
	// Pages is how many pages an archive has. -1 when it can't be read.
	Pages int
}

// FileLooks returns every look, by path.
func (s *Store) FileLooks() (map[string]FileLook, error) {
	rows, err := s.db.Query(`SELECT path, size, mtime, left_out, pages FROM file_looks WHERE rules = ?`, lookRules)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FileLook{}
	for rows.Next() {
		var p string
		var l FileLook
		if err := rows.Scan(&p, &l.Stamp.Size, &l.Stamp.MTime, &l.LeftOut, &l.Pages); err != nil {
			return nil, err
		}
		out[p] = l
	}
	return out, rows.Err()
}

// LeftOut reports whether the file at path, as it is now, was found to be no
// comic.
func (s *Store) LeftOut(path string, now FileStamp) (out bool) {
	s.db.QueryRow(`SELECT left_out FROM file_looks WHERE path = ? AND rules = ? AND size = ? AND mtime = ?`,
		path, lookRules, now.Size, now.MTime).Scan(&out)
	return out
}

// SaveFileLooks notes looks, and forgets the ones of the paths in gone.
func (s *Store) SaveFileLooks(looks map[string]FileLook, gone []string) error {
	if len(looks)+len(gone) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for p, l := range looks {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO file_looks (path, size, mtime, rules, left_out, pages) VALUES (?, ?, ?, ?, ?, ?)`,
			p, l.Stamp.Size, l.Stamp.MTime, lookRules, l.LeftOut, l.Pages); err != nil {
			return err
		}
	}
	for _, p := range gone {
		if _, err := tx.Exec(`DELETE FROM file_looks WHERE path = ?`, p); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ComicInUse reports whether someone read a comic or chose something for it or
// its series: a match, a name, a detail.
func (s *Store) ComicInUse(id string) (bool, error) {
	var used bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM reading_progress WHERE comic_id = ?1)
		OR EXISTS (SELECT 1 FROM bookmarks WHERE comic_id = ?1 AND gone = 0)
		OR EXISTS (SELECT 1 FROM issue_enrichment WHERE issue_id = ?1 AND (comicvine_issue_id <> 0 OR manual_fields NOT IN ('', '[]')))`, id).Scan(&used); err != nil || used {
		return used, err
	}
	var seriesID string
	if err := s.db.QueryRow(`SELECT COALESCE((SELECT series_id FROM issues WHERE id = ?), '')`, id).Scan(&seriesID); err != nil || seriesID == "" {
		return false, err
	}
	sr, err := s.GetSeries(seriesID)
	if err != nil {
		return false, err
	}
	claims, err := s.SeriesClaims(seriesID)
	return NameTyped(sr) || !claims.Empty(), err
}

// ComicTakeover is a comic that another file of it is listed for from now on:
// "Saga 001.cbz" for "Saga 001.cbr".
type ComicTakeover struct {
	Old, New string // comic ids
	Filename string // of New
}

// TakeOverComics gives New what the database holds for Old. When New is listed
// too, it keeps what it has of its own, and gets the rest: of two reading places
// the one that is further on.
func (s *Store) TakeOverComics(list []ComicTakeover) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	for _, t := range list {
		var series, folder string
		if err := tx.QueryRow(`SELECT i.series_id, s.folder_path FROM issues i JOIN series s ON s.id = i.series_id WHERE i.id = ?`, t.Old).
			Scan(&series, &folder); err != nil {
			return err
		}
		var listed bool
		err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM issues WHERE id = ?)`, t.New).Scan(&listed)
		if err != nil {
			return err
		}
		do := func(q string, args ...any) {
			if err == nil {
				_, err = tx.Exec(q, args...)
			}
		}
		if !listed {
			do(`UPDATE issues SET id = ?, filename = ?, size = 0, mtime = 0 WHERE id = ?`, t.New, t.Filename, t.Old)
		} else {
			// A number that isn't the name's was typed, or came from a match.
			byName, _ := parse.IssueNumber(t.Filename, filepath.Base(folder))
			do(`UPDATE issues SET
					number = CASE WHEN COALESCE(o.number, '') <> '' AND COALESCE(issues.number, '') IN ('', ?3) THEN o.number ELSE issues.number END,
					format = COALESCE(NULLIF(issues.format, ''), o.format),
					writer = COALESCE(NULLIF(issues.writer, ''), o.writer),
					penciller = COALESCE(NULLIF(issues.penciller, ''), o.penciller)
				FROM (SELECT number, format, writer, penciller FROM issues WHERE id = ?1) o WHERE issues.id = ?2`, t.Old, t.New, byName)
			// The one with something typed in, else the one with a match, else New's.
			const worth = `(CASE WHEN manual_fields NOT IN ('', '[]') THEN 2 ELSE 0 END + (comicvine_issue_id <> 0))`
			do(`DELETE FROM issue_enrichment WHERE issue_id = ?2 AND `+worth+` < (SELECT `+worth+` FROM issue_enrichment WHERE issue_id = ?1)`, t.Old, t.New)
			do(`DELETE FROM issue_pick WHERE issue_id = ?1 AND EXISTS (SELECT 1 FROM issue_enrichment WHERE issue_id = ?2 AND comicvine_issue_id <> 0)`, t.Old, t.New)
			do(`DELETE FROM issue_match WHERE issue_id = ?1 AND EXISTS (SELECT 1 FROM issue_match WHERE issue_id = ?2)`, t.Old, t.New)
		}
		// How far, as a share: the files can differ by a page.
		do(`DELETE FROM reading_progress WHERE comic_id = ?2 AND EXISTS (SELECT 1 FROM reading_progress o WHERE o.comic_id = ?1
			AND o.current_page * MAX(reading_progress.total_pages, 1) > reading_progress.current_page * MAX(o.total_pages, 1))`, t.Old, t.New)
		// What a file says and what is to be written into it are the file's own.
		do(`DELETE FROM issue_file_dates WHERE issue_id = ?`, t.Old)
		do(`DELETE FROM page_checks WHERE issue_id = ?`, t.Old)
		do(`DELETE FROM first_pages WHERE issue_id = ?`, t.Old)
		do(`DELETE FROM metadata_writeback WHERE comic_id = ?`, t.Old)
		do(keepDigests, t.Old, t.New) // an e-reader has the old file
		for _, c := range comicIDTables {
			do(`UPDATE OR IGNORE `+c.table+` SET `+c.col+` = ? WHERE `+c.col+` = ?`, t.New, t.Old)
		}
		for _, c := range comicIDTables { // what New had already
			do(`DELETE FROM `+c.table+` WHERE `+c.col+` = ?`, t.Old)
		}
		do(moveChosenCover, t.New, t.Old)
		do(`DELETE FROM issues WHERE id = ?`, t.Old)
		do(`UPDATE bookmarks SET changed_at = ? WHERE comic_id = ?`, time.Now().UnixMilli(), t.New)
		if err == nil {
			err = noteMovedTx(tx, movedComic, t.Old, t.New)
		}
		if o, n := idPath(t.Old), idPath(t.New); o != "" && n != "" {
			do(`UPDATE series SET cover_path = ? WHERE id = ? AND cover_path = ?`, n, series, o)
		}
		do(`UPDATE reading_progress SET updated_at = CURRENT_TIMESTAMP WHERE comic_id = ?`, t.New)
		do(`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id = ?`, series)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

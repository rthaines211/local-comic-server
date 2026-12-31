package store

import (
	"encoding/json"
	"path/filepath"
	"time"
)

// What reading every page of each comic found (server/page_check.go). A result
// counts only while the file is as it was. page_check_run has one row: the check
// that is on, or was last. It is kept so that one can go on after a restart.
const pageChecksSchema = `
	CREATE TABLE IF NOT EXISTS page_checks (
		issue_id   TEXT PRIMARY KEY REFERENCES issues(id) ON DELETE CASCADE,
		size       INTEGER NOT NULL,
		mtime      INTEGER NOT NULL,
		checked_at INTEGER NOT NULL,            -- ms
		pages      INTEGER NOT NULL DEFAULT 0,
		damaged    TEXT NOT NULL DEFAULT '',    -- JSON, pages from 0
		problem    TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_page_checks_problem ON page_checks(problem) WHERE problem <> '';
	CREATE TABLE IF NOT EXISTS page_check_run (
		id          INTEGER PRIMARY KEY CHECK (id = 1),
		started_at  INTEGER NOT NULL,           -- ms
		finished_at INTEGER NOT NULL DEFAULT 0
	);`

// stillChecked says that a result (p) is about the file as it is now (i).
const stillChecked = `(i.size = 0 OR i.size = p.size) AND (i.mtime = 0 OR i.mtime = p.mtime)`

// PageCheck is what reading a whole comic found.
type PageCheck struct {
	FileStamp
	Pages   int
	Damaged []int  // from 0
	Problem string // archive.Problem and the like, "" when nothing is wrong
}

// CheckedComic is a comic with something wrong, for the list.
type CheckedComic struct {
	UnreadableComic
	Pages   int
	Damaged []int
}

// PageCheckRun is a check of the whole library.
type PageCheckRun struct {
	Started, Finished time.Time // zero when there was none, and while it isn't done
	Checked, Total    int
}

// StartPageCheck starts a check, or goes on with the one that was stopped.
func (s *Store) StartPageCheck() error {
	_, err := s.db.Exec(`INSERT INTO page_check_run (id, started_at) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET started_at = excluded.started_at, finished_at = 0 WHERE finished_at > 0`, time.Now().UnixMilli())
	return err
}

func (s *Store) FinishPageCheck() error {
	_, err := s.db.Exec(`UPDATE page_check_run SET finished_at = ?`, time.Now().UnixMilli())
	return err
}

// PageCheckRun is the check that is on, or was last, and how far it came.
func (s *Store) PageCheckRun() (r PageCheckRun, err error) {
	var from, to int64
	err = s.db.QueryRow(`SELECT COALESCE(MAX(started_at), 0), COALESCE(MAX(finished_at), 0) FROM page_check_run`).Scan(&from, &to)
	if err != nil || from == 0 {
		return r, err
	}
	r.Started = time.UnixMilli(from)
	if to > 0 {
		r.Finished = time.UnixMilli(to)
	}
	err = s.db.QueryRow(`SELECT COUNT(*), COUNT(p.issue_id) FROM issues i
		LEFT JOIN page_checks p ON p.issue_id = i.id AND p.checked_at >= ? AND `+stillChecked, from).Scan(&r.Total, &r.Checked)
	return r, err
}

// ListUncheckedComics lists the comics that the check that is on still has to
// read, by series.
func (s *Store) ListUncheckedComics() ([]UnreadableComic, error) {
	return s.listComics(`SELECT i.id, s.id, s.folder_path, i.filename, i.root, ''
		FROM issues i JOIN series s ON s.id = i.series_id
		LEFT JOIN page_checks p ON p.issue_id = i.id AND p.checked_at >= (SELECT started_at FROM page_check_run) AND ` + stillChecked + `
		WHERE p.issue_id IS NULL ORDER BY s.name COLLATE NOCASE, s.id, i.position`)
}

// SavePageCheck notes what reading a comic found. One that left meanwhile is
// passed over.
func (s *Store) SavePageCheck(issueID string, c PageCheck) error {
	damaged := ""
	if len(c.Damaged) > 0 {
		b, err := json.Marshal(c.Damaged)
		if err != nil {
			return err
		}
		damaged = string(b)
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO page_checks (issue_id, size, mtime, checked_at, pages, damaged, problem)
		SELECT id, ?, ?, ?, ?, ?, ? FROM issues WHERE id = ?`,
		c.Size, c.MTime, time.Now().UnixMilli(), c.Pages, damaged, c.Problem, issueID)
	return err
}

// ListBadComics lists the comics in which reading every page found something
// wrong, by series.
func (s *Store) ListBadComics() ([]CheckedComic, error) {
	rows, err := s.db.Query(`SELECT i.id, s.id, s.folder_path, i.filename, i.root, p.problem, p.pages, p.damaged
		FROM page_checks p JOIN issues i ON i.id = p.issue_id JOIN series s ON s.id = i.series_id
		WHERE p.problem <> '' AND ` + stillChecked + ` ORDER BY s.name COLLATE NOCASE, s.id, i.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckedComic
	for rows.Next() {
		var c CheckedComic
		var folder, filename, root, damaged string
		if err := rows.Scan(&c.ID, &c.SeriesID, &folder, &filename, &root, &c.Problem, &c.Pages, &damaged); err != nil {
			return nil, err
		}
		if damaged != "" {
			if err := json.Unmarshal([]byte(damaged), &c.Damaged); err != nil {
				return nil, err
			}
		}
		c.Path = filepath.Join(IssueDir(folder, c.ID, filename, root), filename)
		out = append(out, c)
	}
	return out, rows.Err()
}

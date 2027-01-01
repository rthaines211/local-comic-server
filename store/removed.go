package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A series that leaves the library (its folder was taken out of the settings,
// deleted, or moved where LCS doesn't look) takes its match, typed details and
// annual choices with it. They are kept here for a while, and put back when the
// same files are. What is kept by comic id with no foreign key (reading places,
// bookmarks, lists) never goes away and isn't in here.
const removedKeep = 30 * 24 * time.Hour

const removedSchema = `
	-- Series no longer in the library: every row they had, as JSON by table.
	CREATE TABLE IF NOT EXISTS removed_series (
		folder_path TEXT PRIMARY KEY,
		series_id   TEXT NOT NULL,
		removed_at  INTEGER NOT NULL,
		data        TEXT NOT NULL
	);
	-- The user's annual choices that name a removed series, on either side.
	CREATE TABLE IF NOT EXISTS removed_annuals (
		annual_id  TEXT PRIMARY KEY,
		parent_id  TEXT,
		suggest_id TEXT NOT NULL DEFAULT '',
		removed_at INTEGER NOT NULL
	);
	-- Comics that left a series which is still here (store/removed_issues.go).
	CREATE TABLE IF NOT EXISTS removed_issues (
		issue_id   TEXT PRIMARY KEY,
		series_id  TEXT NOT NULL,
		matched_to TEXT NOT NULL,
		removed_at INTEGER NOT NULL,
		data       TEXT NOT NULL
	);
	-- The inode each library folder had when a scan last trusted it: see
	-- server/root_device.go.
	CREATE TABLE IF NOT EXISTS library_folders (
		path  TEXT PRIMARY KEY,
		inode INTEGER NOT NULL
	);
	-- Folders below a library folder that another drive or share was mounted on
	-- in the last scan that saw them.
	CREATE TABLE IF NOT EXISTS inner_mounts (path TEXT PRIMARY KEY);`

// removedTables are the tables whose rows go when their series does, parents
// first. A new one with ON DELETE CASCADE belongs here (TestRemovedTables).
var removedTables = []keptTable{
	{"series", "id = ?"},
	{"issues", "series_id = ?"},
	{"series_genres", "series_id = ?"},
	{"series_enrichment", "series_id = ?"},
	{"enrichment_state", "series_id = ?"},
	{"series_match", "series_id = ?"},
	{"series_match_before", "series_id = ?"},
	{"name_offers", "series_id = ?"},
	{"issue_enrichment", "issue_id IN (SELECT id FROM issues WHERE series_id = ?)"},
	{"issue_match", "issue_id IN (SELECT id FROM issues WHERE series_id = ?)"},
	{"issue_pick", "issue_id IN (SELECT id FROM issues WHERE series_id = ?)"},
	{"issue_match_before", "issue_id IN (SELECT id FROM issues WHERE series_id = ?)"},
	{"issue_file_dates", "issue_id IN (SELECT id FROM issues WHERE series_id = ?)"},
	{"page_checks", "issue_id IN (SELECT id FROM issues WHERE series_id = ?)"},
	{"first_pages", "issue_id IN (SELECT id FROM issues WHERE series_id = ?)"},
}

type keptTable = struct{ table, where string }

// rowKeeper returns a function that gives every row of tables for one id, as
// JSON by table.
func rowKeeper(tx *sql.Tx, tables []keptTable) (func(id string) (string, error), error) {
	reads := make([]string, len(tables))
	for i, t := range tables {
		cols, err := tableColumns(tx, t.table)
		if err != nil {
			return nil, err
		}
		var parts []string
		for _, c := range cols {
			// JSON has no bytes; every column here is text or a number.
			parts = append(parts, fmt.Sprintf(`'%s', CASE typeof(%s) WHEN 'blob' THEN CAST(%s AS TEXT) ELSE %s END`, c, c, c, c))
		}
		reads[i] = `SELECT json_group_array(json_object(` + strings.Join(parts, ", ") + `)) FROM ` + t.table + ` WHERE ` + t.where
	}
	return func(id string) (string, error) {
		data := map[string]json.RawMessage{}
		for i, t := range tables {
			var rows string
			if err := tx.QueryRow(reads[i], id).Scan(&rows); err != nil {
				return "", fmt.Errorf("keeping %s of %s: %w", t.table, id, err)
			}
			data[t.table] = json.RawMessage(rows)
		}
		b, err := json.Marshal(data)
		return string(b), err
	}, nil
}

// putRowsBack inserts what rowKeeper gave.
func putRowsBack(tx *sql.Tx, tables []keptTable, data string) error {
	for _, t := range tables {
		now, err := tableColumns(tx, t.table)
		if err != nil {
			return err
		}
		// Only columns both have: an update may have come in between.
		rows, err := tx.Query(`SELECT DISTINCT k.key FROM json_each(?1, '$.' || ?2) r, json_each(r.value) k`, data, t.table)
		if err != nil {
			return err
		}
		var cols, values []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return err
			}
			if slices.Contains(now, c) {
				cols = append(cols, c)
				values = append(values, `json_extract(value, '$.`+c+`')`)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(cols) == 0 {
			continue
		}
		// OR IGNORE: a comic at the same path in another library folder has
		// the id already, and the scan decides who lists it.
		if _, err := tx.Exec(`INSERT OR IGNORE INTO `+t.table+` (`+strings.Join(cols, ", ")+`)
			SELECT `+strings.Join(values, ", ")+` FROM json_each(?1, '$.' || ?2)`, data, t.table); err != nil {
			return fmt.Errorf("%s: %w", t.table, err)
		}
	}
	return nil
}

func tableColumns(tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

// RemoveSeries takes series out of the library, keeping their rows for
// removedKeep. If those can't be kept, nothing is removed.
func (s *Store) RemoveSeries(ids []string, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	keep, err := rowKeeper(tx, removedTables)
	if err != nil {
		return err
	}
	for _, id := range ids { // before any goes: a choice can name two of them
		if _, err := tx.Exec(`INSERT OR REPLACE INTO removed_annuals (annual_id, parent_id, suggest_id, joined, through_id, removed_at)
			SELECT annual_id, parent_id, suggest_id, joined, through_id, ?1 FROM series_annuals WHERE set_by = 'user' AND (annual_id = ?2 OR parent_id = ?2)`,
			now.Unix(), id); err != nil {
			return err
		}
	}
	for _, id := range ids {
		data, err := keep(id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO removed_series (folder_path, series_id, removed_at, data)
			SELECT folder_path, id, ?, ? FROM series WHERE id = ?`, now.Unix(), data, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM series WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ForgetRemoved drops what has been kept for removedKeep.
func (s *Store) ForgetRemoved(now time.Time) error {
	for _, table := range []string{"removed_series", "removed_annuals", "removed_issues"} {
		if _, err := s.db.Exec(`DELETE FROM `+table+` WHERE removed_at < ?`, now.Add(-removedKeep).Unix()); err != nil {
			return err
		}
	}
	return nil
}

// RemovedSeries is a series that left the library and can still come back.
type RemovedSeries struct {
	ID, Folder string
	Issues     []IssueFile
}

// ListRemoved lists the series that are kept, the latest removed first.
func (s *Store) ListRemoved() ([]RemovedSeries, error) {
	rows, err := s.db.Query(`SELECT r.series_id, r.folder_path, COALESCE(json_extract(i.value, '$.id'), ''),
			COALESCE(json_extract(i.value, '$.filename'), ''), COALESCE(json_extract(i.value, '$.size'), 0), COALESCE(json_extract(i.value, '$.root'), '')
		FROM removed_series r LEFT JOIN json_each(r.data, '$.issues') i
		ORDER BY r.removed_at DESC, r.folder_path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemovedSeries
	for rows.Next() {
		var id, folder string
		var f IssueFile
		if err := rows.Scan(&id, &folder, &f.ID, &f.Filename, &f.Size, &f.Root); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Folder != folder {
			out = append(out, RemovedSeries{ID: id, Folder: folder})
		}
		if f.ID != "" {
			out[len(out)-1].Issues = append(out[len(out)-1].Issues, f)
		}
	}
	return out, rows.Err()
}

// RestoreReturned puts back the removed series whose folder is in the library
// again. exists says whether a comic is on disk; it is only asked about folders
// that aren't offline. The rows come back as they were, so a scan must follow.
// It returns the folders put back.
func (s *Store) RestoreReturned(exists func(path string) bool) ([]string, error) {
	removed, err := s.ListRemoved()
	if err != nil {
		return nil, err
	}
	var back []string
	for _, r := range removed {
		root, ok := RootOf(r.Folder)
		if !ok || RootOffline(root) {
			continue
		}
		var issues []Issue
		for _, f := range r.Issues {
			issues = append(issues, Issue{ID: f.ID, Filename: f.Filename, Root: f.Root})
		}
		from, ok := rootOfIDs(r.Folder, issues)
		if !slices.ContainsFunc(issues, func(i Issue) bool {
			if i.Root != "" {
				return !RootOffline(i.Root) && slices.Contains(LibraryRoots(), i.Root) && exists(filepath.Join(IssueDir(r.Folder, i.ID, i.Filename, i.Root), i.Filename))
			}
			if rel, isPath := issuePath(i); ok && isPath {
				return exists(filepath.Join(from, rel))
			}
			return exists(filepath.Join(DiskFolder(r.Folder), i.Filename))
		}) {
			continue
		}
		done, err := s.RestoreRemoved(r.Folder)
		if err != nil {
			// The rest can still come back. This one is kept, and tried again.
			log.Printf("store: putting back what was kept of %s: %v", r.Folder, err)
			continue
		}
		if done {
			back = append(back, r.Folder)
		}
	}
	return back, s.restoreAnnualChoices()
}

// RestoreRemoved puts back the series removed from folder. done is false when
// another series has its id or folder now.
func (s *Store) RestoreRemoved(folder string) (done bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var id, data string
	var taken bool
	if err := tx.QueryRow(`SELECT series_id, data, EXISTS (SELECT 1 FROM series s WHERE s.id = r.series_id OR s.folder_path = r.folder_path)
		FROM removed_series r WHERE folder_path = ?`, folder).Scan(&id, &data, &taken); err != nil {
		return false, err
	}
	if taken {
		return false, nil
	}
	if err := putRowsBack(tx, removedTables, data); err != nil {
		return false, err
	}
	if err := tidySeriesTx(tx, id); err != nil { // it can be from before an update
		return false, err
	}
	if err := touchTx(tx, id); err != nil { // devices dropped it
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM removed_series WHERE folder_path = ?`, folder); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// restoreAnnualChoices puts back the user's annual choices whose series are
// both here again. One made since then wins.
func (s *Store) restoreAnnualChoices() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const ready = `FROM removed_annuals r WHERE EXISTS (SELECT 1 FROM series WHERE id = r.annual_id)
		AND (r.parent_id IS NULL OR EXISTS (SELECT 1 FROM series WHERE id = r.parent_id))`
	// One level only, as in SetAnnualParent.
	if _, err := tx.Exec(`INSERT INTO series_annuals (annual_id, parent_id, suggest_id, set_by, joined, through_id)
		SELECT r.annual_id, r.parent_id, r.suggest_id, 'user', r.joined, r.through_id ` + ready + `
			AND NOT EXISTS (SELECT 1 FROM series_annuals u WHERE u.set_by = 'user' AND r.parent_id IS NOT NULL
				AND (u.parent_id = r.annual_id OR (u.annual_id = r.parent_id AND u.parent_id IS NOT NULL)))
		ON CONFLICT(annual_id) DO UPDATE SET parent_id = excluded.parent_id, suggest_id = excluded.suggest_id, set_by = 'user',
			joined = excluded.joined, through_id = excluded.through_id
			WHERE series_annuals.set_by <> 'user'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id IN (SELECT r.annual_id ` + ready +
		`) OR id IN (SELECT r.parent_id ` + ready + `)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM removed_annuals WHERE annual_id IN (SELECT r.annual_id ` + ready + `)`); err != nil {
		return err
	}
	return tx.Commit()
}

// IssueFile is an issue and the file it was last seen as. Size is 0 when no
// scan has noted it yet.
type IssueFile struct {
	ID, Filename string
	Size         int64
	Root         string // see Issue.Root
	MTime        int64  // see FileStamp
}

// ListIssueFiles lists every issue in the library by series.
func (s *Store) ListIssueFiles() (map[string][]IssueFile, error) {
	rows, err := s.db.Query(`SELECT series_id, id, filename, size, mtime, root FROM issues ORDER BY series_id, position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]IssueFile{}
	for rows.Next() {
		var series string
		var f IssueFile
		if err := rows.Scan(&series, &f.ID, &f.Filename, &f.Size, &f.MTime, &f.Root); err != nil {
			return nil, err
		}
		out[series] = append(out[series], f)
	}
	return out, rows.Err()
}

// FileStamp is what a scan notes of a comic's file.
type FileStamp struct {
	Size  int64
	MTime int64 // when it was last changed, in ms
}

// SetIssueStamps notes the file size and time of each issue, by id. Nothing a
// device syncs changes.
func (s *Store) SetIssueStamps(stamps map[string]FileStamp) error {
	if len(stamps) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`UPDATE issues SET size = ?, mtime = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, f := range stamps {
		if _, err := stmt.Exec(f.Size, f.MTime, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FolderInode returns the inode a library folder had when it was last trusted.
func (s *Store) FolderInode(path string) (inode uint64, ok bool) {
	var n int64
	err := s.db.QueryRow(`SELECT inode FROM library_folders WHERE path = ?`, path).Scan(&n)
	return uint64(n), err == nil
}

// SetFolderInode notes the inode of a library folder.
func (s *Store) SetFolderInode(path string, inode uint64) error {
	_, err := s.db.Exec(`INSERT INTO library_folders (path, inode) VALUES (?1, ?2)
		ON CONFLICT(path) DO UPDATE SET inode = ?2 WHERE inode <> ?2`, path, int64(inode))
	return err
}

// InnerMounts lists the folders inside library folders that are known to be
// another drive or share.
func (s *Store) InnerMounts() ([]string, error) {
	rows, err := s.db.Query(`SELECT path FROM inner_mounts ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AddInnerMount notes a folder as another drive or share, or as a link to one.
func (s *Store) AddInnerMount(path string, linked bool) error {
	_, err := s.db.Exec(`INSERT INTO inner_mounts (path, linked) VALUES (?1, ?2)
		ON CONFLICT(path) DO UPDATE SET linked = ?2 WHERE linked <> ?2`, path, linked)
	return err
}

// InnerMountLinked reports whether a noted folder was a link.
func (s *Store) InnerMountLinked(path string) (linked bool) {
	s.db.QueryRow(`SELECT linked FROM inner_mounts WHERE path = ?`, path).Scan(&linked)
	return linked
}

// ForgetInnerMount takes back AddInnerMount.
func (s *Store) ForgetInnerMount(path string) error {
	_, err := s.db.Exec(`DELETE FROM inner_mounts WHERE path = ?`, path)
	return err
}

// IssueStamp is what the last scan noted of a comic's file: zero when nothing.
func (s *Store) IssueStamp(id string) (f FileStamp) {
	s.db.QueryRow(`SELECT size, mtime FROM issues WHERE id = ?`, id).Scan(&f.Size, &f.MTime)
	return f
}

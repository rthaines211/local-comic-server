package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattn/go-sqlite3"
)

// A rename changes the disk first and the rows after, and a crash can come in
// between. So each is written down before it starts (RenameDoing) and struck off
// in the transaction that moves the rows. What stays is what an undo needs. The
// moves package does the disk's half.

// DiskFull reports whether err says that the library file's disk is full.
func DiskFull(err error) bool {
	var e sqlite3.Error
	return errors.As(err, &e) && e.Code == sqlite3.ErrFull
}

const renamesSchema = `
	-- One press of a button: a comic, a folder, a pattern or an organize run.
	CREATE TABLE IF NOT EXISTS rename_batches (
		id   INTEGER PRIMARY KEY AUTOINCREMENT,
		at   INTEGER NOT NULL,
		what TEXT NOT NULL
	);
	-- Each file or folder of it that got another path, in order.
	CREATE TABLE IF NOT EXISTS renames (
		id        INTEGER PRIMARY KEY AUTOINCREMENT,
		batch     INTEGER NOT NULL REFERENCES rename_batches(id) ON DELETE CASCADE,
		is_folder INTEGER NOT NULL,
		root      TEXT NOT NULL, -- library folder
		was       TEXT NOT NULL, -- absolute paths
		now       TEXT NOT NULL,
		state     TEXT NOT NULL,
		series    TEXT NOT NULL DEFAULT '[]' -- RenamedSeries, for a folder
	);`

// keptBatches is how many batches can still be undone.
const keptBatches = 20

type RenameState string

const (
	RenameDoing   RenameState = "doing"   // may or may not have happened on disk
	RenameDone    RenameState = "done"    // can be undone
	RenameUndoing RenameState = "undoing" // may or may not be back on disk
)

// Rename is one file or folder that got another path.
type Rename struct {
	ID       int64
	Batch    int64
	IsFolder bool
	Root     string
	Was, Now string
	State    RenameState
	Series   []RenamedSeries
}

// RenamedSeries is what a folder's new name changed about a series.
type RenamedSeries struct {
	WasID, NowID, WasName, NowName string
}

// RenameBatch is a batch that can be undone.
type RenameBatch struct {
	ID    int64
	At    time.Time
	What  string
	Count int // files and folders that are still under the new name
}

// NewRenameBatch starts a batch, and forgets the ones too old to undo.
func (s *Store) NewRenameBatch(what string, at time.Time) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO rename_batches (at, what) VALUES (?, ?)`, at.Unix(), what)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	// Never one that a crash left half done.
	_, err = s.db.Exec(`DELETE FROM rename_batches WHERE
		id NOT IN (SELECT id FROM rename_batches ORDER BY id DESC LIMIT ?1)
		AND id NOT IN (SELECT batch FROM renames WHERE state <> 'done')
		OR id <> ?2 AND id NOT IN (SELECT batch FROM renames)`, keptBatches, id)
	return id, err
}

// StartRename writes down a rename that is about to happen on disk.
func (s *Store) StartRename(r Rename) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO renames (batch, is_folder, root, was, now, state) VALUES (?, ?, ?, ?, ?, ?)`,
		r.Batch, r.IsFolder, r.Root, r.Was, r.Now, RenameDoing)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// SetRenameState is for a rename that is about to be undone, or that turned out
// not to have been.
func (s *Store) SetRenameState(id int64, state RenameState) error {
	_, err := s.db.Exec(`UPDATE renames SET state = ? WHERE id = ?`, state, id)
	return err
}

// ForgetRename strikes off a rename that didn't happen, or can't be undone.
func (s *Store) ForgetRename(id int64) error {
	_, err := s.db.Exec(`DELETE FROM renames WHERE id = ?`, id)
	return err
}

func (s *Store) listRenames(where string, args ...any) ([]Rename, error) {
	rows, err := s.db.Query(`SELECT id, batch, is_folder, root, was, now, state, series FROM renames WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rename
	for rows.Next() {
		var r Rename
		var series string
		if err := rows.Scan(&r.ID, &r.Batch, &r.IsFolder, &r.Root, &r.Was, &r.Now, &r.State, &series); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(series), &r.Series); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InterruptedRenames lists the renames a crash, or a disk that went away, left
// half done, the oldest first.
func (s *Store) InterruptedRenames() ([]Rename, error) {
	return s.listRenames(`state <> 'done' ORDER BY id`)
}

// RenamesToUndo lists a batch's renames in the order to take them back.
func (s *Store) RenamesToUndo(batch int64) ([]Rename, error) {
	return s.listRenames(`batch = ? AND state = 'done' ORDER BY id DESC`, batch)
}

// LastRenameBatch is the latest batch that can be undone, nil for none.
func (s *Store) LastRenameBatch() (*RenameBatch, error) {
	var b RenameBatch
	var at int64
	err := s.db.QueryRow(`SELECT b.id, b.at, b.what, COUNT(*) FROM rename_batches b JOIN renames r ON r.batch = b.id
		WHERE r.state = 'done' GROUP BY b.id ORDER BY b.id DESC LIMIT 1`).Scan(&b.ID, &at, &b.What, &b.Count)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	b.At = time.Unix(at, 0)
	return &b, err
}

// finishRenameTx marks a rename as done, or strikes it off when it was undone.
func finishRenameTx(tx *sql.Tx, id int64, undo bool, series []RenamedSeries) error {
	if undo {
		_, err := tx.Exec(`DELETE FROM renames WHERE id = ?`, id)
		return err
	}
	b, err := json.Marshal(series)
	if err != nil {
		return err
	}
	if len(series) == 0 {
		b = []byte("[]")
	}
	_, err = tx.Exec(`UPDATE renames SET state = 'done', series = ? WHERE id = ?`, string(b), id)
	return err
}

// leftoverTables hold rows by comic id that stay when the comic goes. One that
// gets the path of a comic that is gone must not get its place too. Sessions
// stay: they count in the statistics.
var leftoverTables = []struct{ table, col string }{
	{"reading_progress", "comic_id"},
	{"bookmarks", "comic_id"},
	{"chapters", "comic_id"},
	{"tagger_state", "comic_id"},
	{"metadata_writeback", "comic_id"},
	{"page_flags", "comic_id"},
}

func clearLeftoversTx(tx *sql.Tx, id string) error {
	for _, t := range leftoverTables {
		if _, err := tx.Exec(`DELETE FROM `+t.table+` WHERE `+t.col+` = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// ComicRename is what one comic's new path changes.
type ComicRename struct {
	Rename   int64 // Rename.ID
	Undo     bool
	Old, New string // comic ids
	Filename string
	Series   string // the series it is in now; "" leaves it where it is
}

// FinishComicRename gives a comic the id of its new path, with everything kept
// by id, and strikes off the rename, in one transaction. A comic the library
// doesn't list is only struck off.
func (s *Store) FinishComicRename(r ComicRename) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	var from string
	err = tx.QueryRow(`SELECT series_id FROM issues WHERE id = ?`, r.Old).Scan(&from)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if r.Old != r.New && !r.Undo { // an undo gives a comic its own path back
			if err := clearLeftoversTx(tx, r.New); err != nil {
				return err
			}
		}
		if err := migrateComicTx(tx, r.Old, r.New, r.Filename); err != nil {
			return err
		}
		if r.Series != "" && r.Series != from {
			if err := changeSeriesTx(tx, r.New, from, r.Series); err != nil {
				return err
			}
		}
	}
	if err := finishRenameTx(tx, r.Rename, r.Undo, nil); err != nil {
		return err
	}
	return tx.Commit()
}

// changeSeriesTx puts a comic that moved to another folder in that one's series.
func changeSeriesTx(tx *sql.Tx, newID, from, to string) error {
	for _, q := range []struct {
		q    string
		args []any
	}{
		{`UPDATE issues SET series_id = ?, root = '' WHERE id = ?`, []any{to, newID}},
		{`UPDATE reading_sessions SET series_id = ? WHERE comic_id = ?`, []any{to, newID}},
		{`UPDATE series SET issue_count = issue_count - 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, []any{from}},
		{`UPDATE series SET issue_count = issue_count + 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, []any{to}},
	} {
		if _, err := tx.Exec(q.q, q.args...); err != nil {
			return err
		}
	}
	// It was the cover of the series it left: the next comic is now.
	if path := idPath(newID); path != "" { // migrateComicTx gave it this one
		var next string
		err := tx.QueryRow(`SELECT id FROM issues WHERE series_id = ? ORDER BY position LIMIT 1`, from).Scan(&next)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(`UPDATE series SET cover_path = ? WHERE id = ? AND cover_path = ?`, idPath(next), from, path); err != nil {
			return err
		}
	}
	for _, id := range []string{from, to} {
		if _, err := reorderTx(tx, id); err != nil {
			return err
		}
	}
	return nil
}

// FolderRename is what a series folder's new name changes: the series in it, and
// those in folders inside it.
type FolderRename struct {
	Series []SeriesInFolder
	Comics []IDPair
}

// SeriesInFolder is a series whose folder has another path.
type SeriesInFolder struct {
	RenamedSeries
	Folder string // series.folder_path
	was    string // before
	Cover  string // series.cover_path, "" keeps it
}

// ErrListed means that a new path is one the library lists already, though
// nothing is there: something else changed on disk since the last scan.
var ErrListed = errors.New("the library lists something else under that name")

// PlanFolderRename works out the rows that change when the folder was becomes
// the folder now. record is what an earlier rename the other way changed, for an
// undo: series get back the ids and names they had.
func (s *Store) PlanFolderRename(root, was, now string, record []RenamedSeries) (FolderRename, error) {
	var plan FolderRename
	inside, err := s.seriesBelow(was)
	if err != nil {
		return plan, err
	}
	// moved is where path p, in or below the folder, is after the rename.
	moved := func(p string) string { return filepath.Clean(now + strings.TrimPrefix(filepath.Clean(p), was)) }
	rel := func(p string) string {
		r, err := filepath.Rel(root, p)
		if err != nil {
			return ""
		}
		return r
	}
	own := "" // the id of the series whose folder it is
	for i := range inside {
		sr := &inside[i]
		in := SeriesInFolder{Folder: moved(sr.FolderPath), was: sr.FolderPath}
		in.WasID, in.WasName = sr.ID, sr.Name
		in.NowID, in.NowName = sr.ID, sr.Name
		// Capitals or signs alone don't change it, and it can have an older id.
		if id := seriesIDIn(root, in.Folder); id != seriesIDIn(root, sr.FolderPath) {
			in.NowID = id
		}
		if sr.FolderPath == was {
			own = sr.ID
			in.NowName = NameAfterRename(sr, filepath.Base(now))
		}
		if was, now := FolderTitle(sr.FolderPath), FolderTitle(in.Folder); was != now &&
			sr.Name == SeriesName(was) && sr.Name != sr.FolderName {
			in.NowName = SeriesName(now) // "Batman/TPB" is named after the folder above too
		}
		for _, r := range record {
			if r.NowID != sr.ID {
				continue
			}
			if r.WasID == sr.ID {
				in.NowID = sr.ID
			} else if taken, err := s.SeriesExists(r.WasID); err != nil {
				return plan, err
			} else if !taken {
				in.NowID = r.WasID
			}
			in.NowName = sr.Name // typed since
			if sr.Name == r.NowName {
				in.NowName = r.WasName
			}
		}
		if in.NowID != sr.ID {
			if taken, err := s.SeriesExists(in.NowID); err != nil {
				return plan, err
			} else if taken {
				return plan, ErrListed
			}
		}
		if cover := filepath.Join(root, sr.CoverPath); sr.CoverPath != "" && within(cover, was) {
			in.Cover = rel(moved(cover))
		}
		plan.Series = append(plan.Series, in)
	}

	comics, err := s.comicsBelow(rel(was), own)
	if err != nil {
		return plan, err
	}
	for _, c := range comics {
		if c.Root != "" && filepath.Clean(c.Root) != root {
			continue // in another library folder
		}
		if r, ok := RootOf(c.folder); c.Root == "" && ok && r != root {
			continue
		}
		dir := IssueDir(c.folder, c.ID, c.Filename, c.Root)
		switch {
		case within(dir, was):
			dir = moved(dir)
		case c.SeriesID == own && strings.EqualFold(dir, was): // its capitals changed since
			dir = now
		default:
			continue
		}
		p := IDPair{Old: c.ID, New: PathToID(rel(filepath.Join(dir, c.Filename)))}
		if p.New != p.Old && s.ComicExists(p.New) {
			return plan, ErrListed
		}
		plan.Comics = append(plan.Comics, p)
	}
	return plan, nil
}

// seriesBelow lists the series whose folder is dir or inside it.
func (s *Store) seriesBelow(dir string) ([]Series, error) {
	rows, err := s.db.Query(`SELECT id, name, folder_name, folder_path, COALESCE(cover_path, '') FROM series
		WHERE folder_path = ?1 OR substr(folder_path, 1, length(?1) + 1) = ?1 || ?2`, dir, string(filepath.Separator))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Series
	for rows.Next() {
		var sr Series
		if err := rows.Scan(&sr.ID, &sr.Name, &sr.FolderName, &sr.FolderPath, &sr.CoverPath); err != nil {
			return nil, err
		}
		out = append(out, sr)
	}
	return out, rows.Err()
}

type comicBelow struct {
	Issue
	folder string // of its series
}

// comicsBelow lists the comics of a series, and those of others whose id starts
// as one in the folder rel would (a few more, so check).
func (s *Store) comicsBelow(rel, seriesID string) ([]comicBelow, error) {
	prefix := PathToID(rel + "/")
	prefix = prefix[:(len(rel)+1)/3*4] // the rest depends on what follows
	rows, err := s.db.Query(`SELECT i.id, i.series_id, i.filename, i.root, s.folder_path FROM issues i JOIN series s ON s.id = i.series_id
		WHERE i.series_id = ?1 OR i.id >= ?2 AND i.id < ?2 || '~'`, seriesID, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []comicBelow
	for rows.Next() {
		var c comicBelow
		if err := rows.Scan(&c.ID, &c.SeriesID, &c.Filename, &c.Root, &c.folder); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// FinishFolderRename changes the rows and strikes off the rename, in one
// transaction.
func (s *Store) FinishFolderRename(rename int64, undo bool, plan FolderRename) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	var record []RenamedSeries
	for _, sr := range plan.Series {
		record = append(record, sr.RenamedSeries)
		if err := migrateSeriesFolderTx(tx, sr.WasID, sr.NowID, sr.Folder, sr.NowName, nil); err != nil {
			return err
		}
		if sr.Cover != "" {
			if _, err := tx.Exec(`UPDATE series SET cover_path = ? WHERE id = ?`, sr.Cover, sr.NowID); err != nil {
				return err
			}
		}
		for _, q := range []string{
			`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id = ?1 AND ?2 = ?2`,
			// A client only re-reads a list whose updated_at moved.
			`UPDATE queues SET updated_at = CURRENT_TIMESTAMP WHERE ?1 <> ?2 AND id IN (SELECT queue_id FROM queue_series WHERE series_id = ?1)`,
			`UPDATE collections SET updated_at = CURRENT_TIMESTAMP WHERE ?1 <> ?2 AND id IN (SELECT collection_id FROM collection_series WHERE series_id = ?1)`,
		} {
			if _, err := tx.Exec(q, sr.NowID, sr.WasID); err != nil {
				return err
			}
		}
	}
	for _, p := range plan.Comics {
		if p.Old == p.New {
			continue
		}
		if !undo {
			if err := clearLeftoversTx(tx, p.New); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE issues SET id = ? WHERE id = ?`, p.New, p.Old); err != nil {
			return err
		}
		if err := migrateComicIDTx(tx, p.Old, p.New); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE reading_progress SET updated_at = CURRENT_TIMESTAMP WHERE comic_id = ?`, p.New); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id = (SELECT series_id FROM issues WHERE id = ?)`, p.New); err != nil {
			return err
		}
	}
	// A drive on a folder inside it is known by that folder's path.
	for _, sr := range plan.Series {
		if _, err := tx.Exec(`UPDATE OR REPLACE inner_mounts SET path = ?2 || substr(path, length(?1) + 1)
			WHERE path = ?1 OR substr(path, 1, length(?1) + 1) = ?1 || ?3`, sr.was, sr.Folder, string(filepath.Separator)); err != nil {
			return err
		}
	}
	if undo {
		// A file in it that couldn't get its old name back yet is still noted
		// under the folder's new one.
		if _, err := tx.Exec(`UPDATE renames SET
				was = CASE WHEN substr(renames.was, 1, length(f.now) + 1) = f.now || ?2 THEN f.was || substr(renames.was, length(f.now) + 1) ELSE renames.was END,
				now = CASE WHEN substr(renames.now, 1, length(f.now) + 1) = f.now || ?2 THEN f.was || substr(renames.now, length(f.now) + 1) ELSE renames.now END
			FROM (SELECT was, now FROM renames WHERE id = ?1) f WHERE renames.id > ?1`, rename, string(filepath.Separator)); err != nil {
			return err
		}
	}
	if err := finishRenameTx(tx, rename, undo, record); err != nil {
		return err
	}
	return tx.Commit()
}

// SeriesAt is the id of the series with this folder, "" for none. One that left
// the library because its last comic did comes back.
func (s *Store) SeriesAt(folder string) (string, error) {
	for range 2 {
		var id string
		err := s.db.QueryRow(`SELECT id FROM series WHERE folder_path = ?`, folder).Scan(&id)
		if err == nil || !errors.Is(err, sql.ErrNoRows) {
			return id, err
		}
		if done, err := s.RestoreRemoved(folder); errors.Is(err, sql.ErrNoRows) || err == nil && !done {
			return "", nil
		} else if err != nil {
			return "", err
		}
	}
	return "", nil
}

// ComicFile is where a listed comic's file is.
type ComicFile struct {
	Root     string // library folder
	Dir      string
	Filename string
}

func (s *Store) ComicFile(id string) (ComicFile, error) {
	var f ComicFile
	var folder string
	err := s.db.QueryRow(`SELECT s.folder_path, i.filename, i.root FROM issues i JOIN series s ON s.id = i.series_id
		WHERE i.id = ?`, id).Scan(&folder, &f.Filename, &f.Root)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	if err != nil {
		return f, err
	}
	f.Dir = IssueDir(folder, id, f.Filename, f.Root)
	if f.Root == "" {
		var ok bool
		if f.Root, ok = RootOf(DiskFolder(folder)); !ok {
			f.Root = filepath.Dir(DiskFolder(folder))
		}
	}
	return f, nil
}

// ComicFolders lists every folder that holds a listed comic, but none that is
// offline.
func (s *Store) ComicFolders() ([]string, error) {
	rows, err := s.db.Query(`SELECT s.folder_path, i.id, i.filename, i.root FROM issues i JOIN series s ON s.id = i.series_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var out []string
	for rows.Next() {
		var folder, id, filename, root string
		if err := rows.Scan(&folder, &id, &filename, &root); err != nil {
			return nil, err
		}
		if dir := IssueDir(folder, id, filename, root); !seen[dir] {
			seen[dir] = true
			if !FolderOffline(dir) {
				out = append(out, dir)
			}
		}
	}
	return out, rows.Err()
}

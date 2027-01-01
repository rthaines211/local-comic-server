package store

import (
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"time"
)

// IDPair holds an old and new path-derived ID for a single comic/issue.
type IDPair struct {
	Old, New string
	// Filename, when set, replaces issues.filename too (a case-only file
	// rename); empty keeps it.
	Filename string
}

// comicIDTables lists every table that keys rows by comic/issue ID (excluding issues itself).
var comicIDTables = []struct{ table, col string }{
	{"reading_progress", "comic_id"},
	{"bookmarks", "comic_id"},
	{"reading_sessions", "comic_id"},
	{"chapters", "comic_id"},
	{"tagger_state", "comic_id"},
	{"issue_enrichment", "issue_id"}, // FK to issues(id) — update issues.id first
	{"metadata_writeback", "comic_id"},
	{"story_arc_issues", "issue_id"},
	{"issue_match", "issue_id"},
	{"issue_match_before", "issue_id"},
	{"issue_pick", "issue_id"},
	{"announced_issues", "comic_id"},
	{"page_flags", "comic_id"},
	{"issue_file_dates", "issue_id"},
	{"annual_order", "issue_id"},
	{"annual_order", "after_id"},
	{"device_reading", "comic_id"},
	{"unread_marks", "comic_id"},
	{"page_checks", "issue_id"},
	{"first_pages", "issue_id"},
	{"kosync_documents", "comic_id"},
	{"kosync_aliases", "comic_id"},
	{"kosync_progress", "comic_id"},
	{"kosync_held", "comic_id"},
	{"place_import_items", "comic_id"},
	{"comic_covers", "comic_id"},
	{"ratings", "comic_id"},
	{"typed_at", "id"},
}

// idPath is the path below the library folder that a comic id holds, "" for none.
func idPath(id string) string {
	b, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return ""
	}
	return string(b)
}

// migrateComicIDTx remaps all comic-keyed rows within an existing transaction.
// Caller must have already updated issues.id to newID before calling this.
func migrateComicIDTx(tx *sql.Tx, oldID, newID string) error {
	for _, m := range comicIDTables {
		// UPDATE OR REPLACE: if a row with newID already exists (including secondary UNIQUE constraints
		// like bookmarks' (comic_id,page_num)), the conflicting row is silently replaced. Callers must
		// ensure the new ID has no live data; renames guarantee this because the target path didn't exist.
		res, err := tx.Exec(`UPDATE OR REPLACE `+m.table+` SET `+m.col+`=? WHERE `+m.col+`=?`,
			newID, oldID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n > 0 && m.table == "bookmarks" {
			if _, err := tx.Exec(`UPDATE bookmarks SET changed_at = ? WHERE comic_id = ?`, time.Now().UnixMilli(), newID); err != nil {
				return err
			}
		}
		if n > 0 && m.table == "ratings" {
			if _, err := tx.Exec(`UPDATE ratings SET changed_at = ? WHERE comic_id = ?`, time.Now().UnixMilli(), newID); err != nil {
				return err
			}
		}
		if n > 0 && m.table == "story_arc_issues" {
			// A client only re-reads a list whose updated_at moved.
			if _, err := tx.Exec(`UPDATE story_arcs SET updated_at = CURRENT_TIMESTAMP
				WHERE id IN (SELECT arc_id FROM story_arc_issues WHERE issue_id = ?)`, newID); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(moveChosenCover, newID, oldID); err != nil {
		return err
	}
	return noteMovedTx(tx, movedComic, oldID, newID)
}

// moveChosenCover keeps a series' picked cover when its comic gets another id. It
// isn't in comicIDTables, whose rows can go with a comic: this one is a series.
const moveChosenCover = `UPDATE series SET chosen_cover = ? WHERE chosen_cover = ? AND chosen_cover <> ''`

// MigrateComicIDFull remaps a comic's path-derived ID everywhere,
// including the issues row itself (id + filename). Runs in one transaction.
func (s *Store) MigrateComicIDFull(oldID, newID, newFilename string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Defer FK checks so we can reorder statements freely within the tx.
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}

	if err := migrateComicTx(tx, oldID, newID, newFilename); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateComicTx is MigrateComicIDFull within a transaction that defers foreign
// keys.
func migrateComicTx(tx *sql.Tx, oldID, newID, newFilename string) error {
	// Update issues.id first so issue_enrichment FK (→ issues.id) stays valid.
	if _, err := tx.Exec(`UPDATE issues SET id=?, filename=? WHERE id=?`,
		newID, newFilename, oldID); err != nil {
		return err
	}
	if err := migrateComicIDTx(tx, oldID, newID); err != nil {
		return err
	}
	// The series' cover is this comic's.
	if was, now := idPath(oldID), idPath(newID); was != "" && now != "" {
		if _, err := tx.Exec(`UPDATE series SET cover_path=? WHERE cover_path=? AND id=(SELECT series_id FROM issues WHERE id=?)`,
			now, was, newID); err != nil {
			return err
		}
	}
	// Bump updated_at so delta-sync clients learn about the rename. /sync filters
	// by updated_at; without this the migrated progress row and its series keep
	// their old timestamps, so a client that had already synced the old ID never
	// fetches the new one (and keeps showing the stale, now-nonexistent file).
	if _, err := tx.Exec(`UPDATE reading_progress SET updated_at=CURRENT_TIMESTAMP WHERE comic_id=?`, newID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE series SET updated_at=CURRENT_TIMESTAMP
		WHERE id=(SELECT series_id FROM issues WHERE id=?)`, newID); err != nil {
		return err
	}
	return reorderOf(tx, newID)
}

// MigrateSeriesFolder remaps a series ID (and all of its issues' IDs) after the
// series folder is renamed on disk. Caller computes the new IDs; this method only
// rewrites rows, in one transaction.
func (s *Store) MigrateSeriesFolder(oldSeriesID, newSeriesID, newFolderPath, newName string, issueIDs []IDPair) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Defer FK checks so we can reorder statements freely within the tx.
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	if err := migrateSeriesFolderTx(tx, oldSeriesID, newSeriesID, newFolderPath, newName, issueIDs); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateSeriesFolderTx is MigrateSeriesFolder within a transaction that defers
// foreign keys.
func migrateSeriesFolderTx(tx *sql.Tx, oldSeriesID, newSeriesID, newFolderPath, newName string, issueIDs []IDPair) error {
	// 1. Update series.id, name, folder_path, and cover_path first — child tables reference it.
	// cover_path is a comic's path below the library folder ("DC/Batman/001.cbz").
	// When the series' folder is renamed, its name in there is too.
	var cover, oldFolder string
	_ = tx.QueryRow(`SELECT COALESCE(cover_path,''), folder_path FROM series WHERE id=?`, oldSeriesID).Scan(&cover, &oldFolder)
	if dir := filepath.Dir(cover); dir != "." && filepath.Base(dir) == filepath.Base(DiskFolder(oldFolder)) {
		cover = filepath.Join(filepath.Dir(dir), filepath.Base(DiskFolder(newFolderPath)), filepath.Base(cover))
	}
	if _, err := tx.Exec(`UPDATE series SET id=?, name=?, folder_path=?, cover_path=? WHERE id=?`,
		newSeriesID, newName, newFolderPath, filepath.ToSlash(cover), oldSeriesID); err != nil {
		return err
	}

	if newSeriesID != oldSeriesID {
		if err := noteMovedTx(tx, movedSeries, oldSeriesID, newSeriesID); err != nil {
			return err
		}
		// To a client it is another series, and the lists it is in have changed:
		// it only re-reads what has a new updated_at.
		for _, q := range []string{
			`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id = ?1 AND ?2 = ?2`,
			`UPDATE queues SET updated_at = CURRENT_TIMESTAMP WHERE ?1 = ?1 AND id IN (SELECT queue_id FROM queue_series WHERE series_id = ?2)`,
			`UPDATE collections SET updated_at = CURRENT_TIMESTAMP WHERE ?1 = ?1 AND id IN (SELECT collection_id FROM collection_series WHERE series_id = ?2)`,
			`UPDATE series_reader SET changed_at = CAST(strftime('%s', 'now') AS INTEGER) * 1000 + 999 WHERE ?1 = ?1 AND series_id = ?2`,
		} {
			if _, err := tx.Exec(q, newSeriesID, oldSeriesID); err != nil {
				return err
			}
		}
	}

	// 2. Remap all series-keyed child tables.
	// UPDATE OR REPLACE: if a conflicting row with newSeriesID already exists, it is silently replaced.
	// Caller guarantees the target series ID has no live data (folder rename ensures this).
	for _, tbl := range []struct{ table, col string }{
		{"issues", "series_id"},
		{"series_genres", "series_id"},
		{"series_enrichment", "series_id"},
		{"enrichment_state", "series_id"},
		{"collection_series", "series_id"},
		{"queue_series", "series_id"},
		{"reading_sessions", "series_id"},
		{"series_match", "series_id"},
		{"series_covers", "series_id"},
		{"series_reader", "series_id"},
		{"typed_at", "id"},
		{"series_match_before", "series_id"},
		{"name_offers", "series_id"},
		{"changes", "series_id"},
		{"series_annuals", "annual_id"},
		{"series_annuals", "parent_id"},
		{"series_annuals", "suggest_id"},
		{"series_annuals", "through_id"},
		{"removed_issues", "series_id"},
		{"removed_annuals", "annual_id"}, // choices waiting for the other series
		{"removed_annuals", "parent_id"},
		{"removed_annuals", "through_id"},
	} {
		if _, err := tx.Exec(`UPDATE OR REPLACE `+tbl.table+` SET `+tbl.col+`=? WHERE `+tbl.col+`=?`,
			newSeriesID, oldSeriesID); err != nil {
			return err
		}
	}

	// 3. Per-issue ID migration: update issues.id then all comic-keyed tables.
	for _, p := range issueIDs {
		if _, err := tx.Exec(`UPDATE issues SET id=?, filename=COALESCE(NULLIF(?, ''), filename) WHERE id=?`,
			p.New, p.Filename, p.Old); err != nil {
			return err
		}
		if err := migrateComicIDTx(tx, p.Old, p.New); err != nil {
			return err
		}
		// Bump so delta-sync clients pick up the new ID (see MigrateComicIDFull).
		if _, err := tx.Exec(`UPDATE reading_progress SET updated_at=CURRENT_TIMESTAMP WHERE comic_id=?`, p.New); err != nil {
			return err
		}
	}
	return nil
}

// SeriesMove is a series whose folder is somewhere else on disk now.
type SeriesMove struct {
	From, To string // series ids
	Folder   string
	Name     string
	Cover    string   // cover_path in the new folder
	Issues   []IDPair // the comics found again; the others are dropped
}

// MoveSeries gives each series the ids of its new folder, with everything kept
// by id, in one transaction. They go by way of ids nobody has, because folders
// can trade names ("Batman" is "Batman (2011)" now, and "Batman New" is
// "Batman"). A series outside moves must not have one of the new ids.
func (s *Store) MoveSeries(moves []SeriesMove) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	const via = "moving:" // no series or comic id has a colon
	for _, m := range moves {
		found := map[string]bool{}
		out := make([]IDPair, len(m.Issues))
		for i, p := range m.Issues {
			found[p.Old] = true
			out[i] = IDPair{Old: p.Old, New: via + p.Old}
		}
		had, err := issueIDsTx(tx, m.From)
		if err != nil {
			return err
		}
		for _, id := range had {
			if !found[id] {
				if _, err := tx.Exec(`DELETE FROM issues WHERE id = ?`, id); err != nil {
					return err
				}
			}
		}
		if err := migrateSeriesFolderTx(tx, m.From, via+m.From, via+m.From, m.Name, out); err != nil {
			return err
		}
	}
	for _, m := range moves {
		in := make([]IDPair, len(m.Issues))
		for i, p := range m.Issues {
			in[i] = IDPair{Old: via + p.Old, New: p.New, Filename: p.Filename}
			// The path held another comic of a series that lists this folder too.
			if _, err := tx.Exec(`DELETE FROM issues WHERE id = ?`, p.New); err != nil {
				return err
			}
		}
		if err := migrateSeriesFolderTx(tx, via+m.From, m.To, m.Folder, m.Name, in); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE series SET cover_path = ?, issue_count = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			filepath.ToSlash(m.Cover), len(m.Issues), m.To); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE OR REPLACE pipeline_pending SET series_id = ? WHERE series_id = ?`, m.To, m.From); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ComicMove is a comic whose file has another path now.
type ComicMove struct {
	Old, New string // comic ids
	Filename string
	From, To string // series ids; the same for a file renamed in its folder
	// Number takes the place of WasNumber, the one that came from the old name.
	WasNumber, Number string
	Root              string // Issue.Root in the series To
}

// MoveComics gives each comic the id of its new path, with everything kept by
// id, in one transaction. They go by way of ids nobody has, because files can
// trade names (002 is 003 now, and 003 is 004). Every To must exist.
func (s *Store) MoveComics(moves []ComicMove) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	const via = "moving:" // no comic id has a colon
	for _, m := range moves {
		if _, err := tx.Exec(`UPDATE issues SET id = ? WHERE id = ?`, via+m.Old, m.Old); err != nil {
			return err
		}
		if err := migrateComicIDTx(tx, m.Old, via+m.Old); err != nil {
			return err
		}
	}
	for _, m := range moves {
		// Another comic had the path, and its file is gone.
		if _, err := tx.Exec(`DELETE FROM issues WHERE id = ?`, m.New); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE issues SET id = ?1, filename = ?2, series_id = ?3, root = ?7,
				number = CASE WHEN ?4 <> '' AND ?5 <> '' AND number = ?4 THEN ?5 ELSE number END
			WHERE id = ?6`, m.New, m.Filename, m.To, m.WasNumber, m.Number, via+m.Old, m.Root); err != nil {
			return err
		}
		if err := migrateComicIDTx(tx, via+m.Old, m.New); err != nil {
			return err
		}
		if m.From != m.To {
			if _, err := tx.Exec(`UPDATE reading_sessions SET series_id = ? WHERE comic_id = ?`, m.To, m.New); err != nil {
				return err
			}
		}
		// Bump so delta-sync clients pick up the new ID (see MigrateComicIDFull).
		if _, err := tx.Exec(`UPDATE reading_progress SET updated_at = CURRENT_TIMESTAMP WHERE comic_id = ?`, m.New); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id IN (?, ?)`, m.From, m.To); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func issueIDsTx(tx *sql.Tx, seriesID string) ([]string, error) {
	rows, err := tx.Query(`SELECT id FROM issues WHERE series_id = ?`, seriesID)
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

// MigrateComicToSeries moves one comic to another series after its file moved
// folders on disk: new path-derived ID, new series membership, counts and
// sync timestamps on both series. Filename is unchanged — a cross-folder move
// keeps the name; retitling is a separate rename.
func (s *Store) MigrateComicToSeries(oldID, newID, newSeriesID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}

	var oldSeriesID string
	if err := tx.QueryRow(`SELECT series_id FROM issues WHERE id=?`, oldID).
		Scan(&oldSeriesID); err != nil {
		return err
	}

	if _, err := tx.Exec(`UPDATE issues SET id=?, series_id=? WHERE id=?`,
		newID, newSeriesID, oldID); err != nil {
		return err
	}
	if err := migrateComicIDTx(tx, oldID, newID); err != nil {
		return err
	}

	if _, err := tx.Exec(`UPDATE series SET issue_count=issue_count-1,
		updated_at=CURRENT_TIMESTAMP WHERE id=?`, oldSeriesID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE series SET issue_count=issue_count+1,
		updated_at=CURRENT_TIMESTAMP WHERE id=?`, newSeriesID); err != nil {
		return err
	}
	// Same delta-sync rationale as MigrateComicIDFull: the client must refetch
	// the progress row under its new ID.
	if _, err := tx.Exec(`UPDATE reading_progress SET updated_at=CURRENT_TIMESTAMP
		WHERE comic_id=?`, newID); err != nil {
		return err
	}
	if err := reorderOf(tx, newID); err != nil {
		return err
	}
	return tx.Commit()
}

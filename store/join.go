package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
)

// JoinedRefusal is the user-facing reason rename, template and organize
// refuse a series whose comics are spread over folders inside its own.
const JoinedRefusal = "This series is spread over several folders. Renaming and organizing it isn't supported yet."

// InSubfolder reports whether an issue's file lives in a folder inside its
// series' own folder ("Naruto/Volume 1" for the series "Naruto"), or below the
// one its comics lie in ("Downloads/Saga 001" for a loose series).
func InSubfolder(seriesFolder, issueID, filename, root string) bool {
	dir := strings.ToLower(IssueDir(seriesFolder, issueID, filename, root))
	return strings.HasPrefix(dir, strings.ToLower(filepath.Clean(DiskFolder(seriesFolder)))+string(filepath.Separator))
}

// JoinedSeries reports whether any issue of the series lives in a folder
// inside the series' own, or in another library folder: a new name for its
// folder would take the two apart.
func (s *Store) JoinedSeries(seriesID string) (bool, error) {
	series, err := s.GetSeries(seriesID)
	if err != nil {
		return false, err
	}
	issues, err := s.ListIssues(seriesID)
	if err != nil {
		return false, err
	}
	for _, iss := range issues {
		if iss.Root != "" || InSubfolder(series.FolderPath, iss.ID, iss.Filename, iss.Root) {
			return true, nil
		}
	}
	return false, nil
}

// SeriesClaims is what a series row holds that joining it to another series
// could lose: which book it is, and what the user typed in by hand.
type SeriesClaims struct {
	Volume    string            // "source:id" of a settled match, "collection" for a confirmed one; "" = none
	Edits     map[string]string // hand-edited series_enrichment columns and their values
	DontMatch bool
}

// Empty reports whether there is nothing to lose.
func (c SeriesClaims) Empty() bool { return c.Volume == "" && len(c.Edits) == 0 }

// Within reports whether a series that keeps d keeps everything in c too.
func (c SeriesClaims) Within(d SeriesClaims) bool {
	if c.Volume != "" && c.Volume != d.Volume {
		return false
	}
	for col, v := range c.Edits {
		if have, ok := d.Edits[col]; !ok || have != v {
			return false
		}
	}
	return true
}

// SeriesClaims reads a series' claims. A series with no match and no edits,
// or none at all, has empty claims.
func (s *Store) SeriesClaims(seriesID string) (SeriesClaims, error) {
	var c SeriesClaims
	m, err := s.GetSeriesMatch(seriesID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return c, err
	}
	if m != nil {
		c.DontMatch = m.DontMatch
		if m.State == MatchStateConfirmed {
			c.Volume = "collection"
			if m.VolumeID != "" {
				c.Volume = m.Source + ":" + m.VolumeID
			}
		}
	}

	var cvID, gcdID int64
	var desc, publisher, creators, manual string
	var year int
	err = s.db.QueryRow(`SELECT comicvine_volume_id, gcd_series_id, description, publisher, start_year, creators, manual_fields
		FROM series_enrichment WHERE series_id = ?`, seriesID).
		Scan(&cvID, &gcdID, &desc, &publisher, &year, &creators, &manual)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if c.Volume == "" { // matched before series_match existed
		if cvID != 0 {
			c.Volume = SourceComicVine + ":" + strconv.FormatInt(cvID, 10)
		} else if gcdID != 0 {
			c.Volume = SourceGCD + ":" + strconv.FormatInt(gcdID, 10)
		}
	}
	values := map[string]string{
		"description": desc, "publisher": publisher,
		"start_year": strconv.Itoa(year), "creators": creators,
		"writer": creators, "penciller": creators,
	}
	var cols []string
	_ = json.Unmarshal([]byte(manual), &cols) // bad JSON -> no edits, as in markManual
	for _, col := range cols {
		if c.Edits == nil {
			c.Edits = map[string]string{}
		}
		c.Edits[col] = values[col]
	}
	return c, nil
}

// JoinSeries moves everything series from holds into series to and deletes
// from, in one transaction: its issues (ids unchanged, so progress, bookmarks
// and issue matches stay put), reading sessions, collections and queues.
// If to doesn't exist it is made from from's row, at folder and with name.
// carry also moves from's match, description and other series metadata,
// replacing what to has; without it they go with from.
func (s *Store) JoinSeries(from, to, folder, name string, carry bool) error {
	was, err := s.GetSeries(from)
	if err != nil {
		return err
	}
	if have, err := s.GetSeries(to); err == nil {
		folder = have.FolderPath
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	root, _ := RootOf(was.FolderPath)
	newRoot, _ := RootOf(folder)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	exec := func(q string, args ...any) {
		if err == nil {
			_, err = tx.Exec(q, args...)
		}
	}
	exec(`INSERT INTO series (id, name, folder_path, issue_count, cover_path, writer, penciller, publisher, year, created_at, hidden)
		SELECT ?, ?, ?, 0, cover_path, writer, penciller, publisher, year, created_at, hidden FROM series WHERE id = ?
		ON CONFLICT(id) DO NOTHING`, to, name, folder, from)
	if root != newRoot { // "" is the root of the series' own folder
		exec(`UPDATE issues SET root = CASE root WHEN '' THEN ?1 WHEN ?2 THEN '' ELSE root END WHERE series_id = ?3`, root, newRoot, from)
	}
	exec(`UPDATE issues SET series_id = ? WHERE series_id = ?`, to, from)
	exec(`UPDATE removed_issues SET series_id = ? WHERE series_id = ?`, to, from)
	exec(`UPDATE reading_sessions SET series_id = ? WHERE series_id = ?`, to, from)
	// A client only re-reads a queue whose updated_at moved.
	exec(`UPDATE queues SET updated_at = CURRENT_TIMESTAMP WHERE id IN (SELECT queue_id FROM queue_series WHERE series_id = ?)`, from)
	exec(`UPDATE collections SET updated_at = CURRENT_TIMESTAMP WHERE id IN (SELECT collection_id FROM collection_series WHERE series_id = ?)`, from)
	for _, table := range []string{"queue_series", "collection_series", "series_genres"} {
		exec(`UPDATE OR IGNORE `+table+` SET series_id = ? WHERE series_id = ?`, to, from)
		exec(`DELETE FROM `+table+` WHERE series_id = ?`, from) // to was in it already
	}
	exec(copySeriesReader, to, from)
	if carry {
		for _, table := range []string{"series_match", "series_match_before", "series_enrichment", "enrichment_state"} {
			exec(`UPDATE OR REPLACE `+table+` SET series_id = ? WHERE series_id = ?`, to, from)
		}
	}
	exec(`UPDATE series_annuals SET parent_id = ? WHERE parent_id = ? AND annual_id <> ?`, to, from, to)
	exec(`UPDATE series_annuals SET through_id = ? WHERE through_id = ?`, to, from)
	exec(`DELETE FROM pipeline_pending WHERE series_id = ?`, from)
	exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP,
		created_at = MIN(created_at, (SELECT created_at FROM series WHERE id = ?)) WHERE id = ?`, from, to)
	exec(`DELETE FROM series WHERE id = ?`, from)
	if err == nil {
		err = noteMovedTx(tx, movedSeries, from, to)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

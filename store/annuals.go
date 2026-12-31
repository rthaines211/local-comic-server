package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// Annuals kept in a folder of their own are a series of their own on disk, in
// matching, writeback and renames: Comic Vine files them that way too. A row
// in series_annuals only changes where they are shown: with parent_id set,
// the annual's issues are listed in the parent series and the annual isn't
// listed itself. Nothing moves, so taking the row away undoes it.

// ErrBadAnnualParent is why SetAnnualParent refuses a pair.
var ErrBadAnnualParent = errors.New("these two series can't be put together")

// ReadAtEnd is the read_after value that puts an annual after the last
// regular issue, whatever its date.
const ReadAtEnd = "end"

// AnnualLink says what is known about one annual series.
type AnnualLink struct {
	AnnualID  string
	ParentID  string // "" = a series of its own
	SuggestID string // the likely parent, when it isn't sure enough to use
	ByUser    bool   // the user decided; a scan leaves it alone
}

func (s *Store) ListAnnualLinks() ([]AnnualLink, error) {
	rows, err := s.db.Query(`SELECT annual_id, COALESCE(parent_id, ''), suggest_id, set_by = 'user' FROM series_annuals ORDER BY annual_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AnnualLink
	for rows.Next() {
		var l AnnualLink
		if err := rows.Scan(&l.AnnualID, &l.ParentID, &l.SuggestID, &l.ByUser); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// AnnualParents maps each annual series shown inside another to that one.
func (s *Store) AnnualParents() (map[string]string, error) {
	links, err := s.ListAnnualLinks()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, l := range links {
		if l.ParentID != "" {
			out[l.AnnualID] = l.ParentID
		}
	}
	return out, nil
}

// SetAutoAnnualLinks replaces every link a scan made with links, leaving the
// user's own alone. Series whose issue list changes are touched, so /sync
// sends them again. It returns how many parents changed.
func (s *Store) SetAutoAnnualLinks(links []AnnualLink) (int, error) {
	old, err := s.ListAnnualLinks()
	if err != nil {
		return 0, err
	}
	was := map[string]AnnualLink{}
	for _, l := range old {
		was[l.AnnualID] = l
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM series_annuals WHERE set_by = 'auto'`); err != nil {
		return 0, err
	}
	changed := 0
	seen := map[string]bool{}
	note := func(before, after AnnualLink) error {
		if before.ParentID != after.ParentID {
			changed++
			return touchTx(tx, after.AnnualID, before.ParentID, after.ParentID)
		}
		if before.SuggestID != after.SuggestID {
			return touchTx(tx, after.AnnualID)
		}
		return nil
	}
	for _, l := range links {
		if was[l.AnnualID].ByUser {
			continue
		}
		seen[l.AnnualID] = true
		if l.ParentID != "" || l.SuggestID != "" {
			if err := putLinkTx(tx, l); err != nil {
				return 0, err
			}
		}
		if err := note(was[l.AnnualID], l); err != nil {
			return 0, err
		}
	}
	for id, l := range was {
		if !l.ByUser && !seen[id] {
			if err := note(l, AnnualLink{AnnualID: id}); err != nil {
				return 0, err
			}
		}
	}
	return changed, tx.Commit()
}

// SetAnnualParent records the user's choice: show annualID inside parentID,
// or with "" keep it a series of its own. Scans leave it as it is.
func (s *Store) SetAnnualParent(annualID, parentID string) error {
	links, err := s.ListAnnualLinks()
	if err != nil {
		return err
	}
	before := AnnualLink{}
	for _, l := range links {
		if l.AnnualID == annualID {
			before = l
		}
		// One level only: a parent is never shown inside something else.
		if parentID != "" && (l.ParentID == annualID || (l.AnnualID == parentID && l.ParentID != "")) {
			return ErrBadAnnualParent
		}
	}
	if annualID == parentID {
		return ErrBadAnnualParent
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := putLinkTx(tx, AnnualLink{AnnualID: annualID, ParentID: parentID, ByUser: true}); err != nil {
		return err
	}
	if err := touchTx(tx, annualID, before.ParentID, parentID); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearAnnualParent forgets the user's choice; the next LinkAnnuals decides.
func (s *Store) ClearAnnualParent(annualID string) error {
	parents, err := s.AnnualParents()
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM series_annuals WHERE annual_id = ?`, annualID); err != nil {
		return err
	}
	if err := touchTx(tx, annualID, parents[annualID]); err != nil {
		return err
	}
	return tx.Commit()
}

func putLinkTx(tx *sql.Tx, l AnnualLink) error {
	by := "auto"
	if l.ByUser {
		by = "user"
	}
	_, err := tx.Exec(`INSERT INTO series_annuals (annual_id, parent_id, suggest_id, set_by) VALUES (?, NULLIF(?, ''), ?, ?)
		ON CONFLICT(annual_id) DO UPDATE SET parent_id = excluded.parent_id, suggest_id = excluded.suggest_id, set_by = excluded.set_by`,
		l.AnnualID, l.ParentID, l.SuggestID, by)
	return err
}

func touchTx(tx *sql.Tx, ids ...string) error {
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := tx.Exec(`UPDATE series SET updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// foldAnnuals drops the series shown inside another from list and counts
// their issues in it.
func (s *Store) foldAnnuals(list []Series) ([]Series, error) {
	parents, err := s.AnnualParents()
	if err != nil || len(parents) == 0 {
		return list, err
	}
	at := map[string]int{}
	out := make([]Series, 0, len(list))
	for _, sr := range list {
		if parents[sr.ID] == "" {
			at[sr.ID] = len(out)
			out = append(out, sr)
		}
	}
	for _, sr := range list {
		i, ok := at[parents[sr.ID]]
		if parents[sr.ID] == "" || !ok {
			continue
		}
		out[i].IssueCount += sr.IssueCount
		if sr.UpdatedAt.After(out[i].UpdatedAt) {
			out[i].UpdatedAt = sr.UpdatedAt
		}
	}
	return out, nil
}

// ListShownSeries is ListSeries as readers see it: annuals that are shown
// inside a series are part of it.
func (s *Store) ListShownSeries() ([]Series, error) {
	list, err := s.ListSeries()
	if err != nil {
		return nil, err
	}
	return s.foldAnnuals(list)
}

// AnnualsOf returns the annual series shown inside seriesID.
func (s *Store) AnnualsOf(seriesID string) ([]Series, error) {
	rows, err := s.db.Query(seriesSelect+`
		JOIN series_annuals sa ON sa.annual_id = s.id
		WHERE sa.parent_id = ? ORDER BY s.name COLLATE NOCASE ASC`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSeries(rows)
}

// GetShownSeries is GetSeries with its annuals counted in. An annual series
// asked for by its own id is still answered as itself.
func (s *Store) GetShownSeries(id string) (*Series, error) {
	sr, err := s.GetSeries(id)
	if err != nil {
		return nil, err
	}
	annuals, err := s.AnnualsOf(id)
	if err != nil {
		return nil, err
	}
	for _, a := range annuals {
		sr.IssueCount += a.IssueCount
		if a.UpdatedAt.After(sr.UpdatedAt) {
			sr.UpdatedAt = a.UpdatedAt
		}
	}
	return sr, nil
}

// ListShownSeriesUpdatedSince is ListSeriesUpdatedSince as readers see it: a
// changed annual means its parent changed.
func (s *Store) ListShownSeriesUpdatedSince(sinceUnixSec int64) ([]Series, error) {
	list, err := s.ListSeriesUpdatedSince(sinceUnixSec)
	if err != nil {
		return nil, err
	}
	parents, err := s.AnnualParents()
	if err != nil || len(parents) == 0 {
		return list, err
	}
	seen := map[string]bool{}
	var out []Series
	for _, sr := range list {
		id := sr.ID
		if p := parents[id]; p != "" {
			id = p
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		shown, err := s.GetShownSeries(id)
		if err != nil {
			return nil, err
		}
		out = append(out, *shown)
	}
	return out, nil
}

// ListShownSeriesIDs lists the ids of the series readers see.
func (s *Store) ListShownSeriesIDs() ([]string, error) {
	return s.listIDs(`SELECT id FROM series WHERE id NOT IN (SELECT annual_id FROM series_annuals WHERE parent_id IS NOT NULL)`)
}

// ShownIssueIDs lists a series' issue ids, its annuals' included.
func (s *Store) ShownIssueIDs(seriesID string) ([]string, error) {
	return s.listIDs(`SELECT id FROM issues WHERE series_id = ?1
		OR series_id IN (SELECT annual_id FROM series_annuals WHERE parent_id = ?1) ORDER BY series_id = ?1 DESC, series_id, position`, seriesID)
}

// SetReadAfter records where the user reads an annual: after issue `after`,
// after the last regular issue (ReadAtEnd), or with "" when it came out.
func (s *Store) SetReadAfter(issueID, after string) error {
	var seriesID string
	err := s.db.QueryRow(`SELECT series_id FROM issues WHERE id = ?`, issueID).Scan(&seriesID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if after == "" {
		_, err = s.db.Exec(`DELETE FROM annual_order WHERE issue_id = ?`, issueID)
	} else {
		_, err = s.db.Exec(`INSERT INTO annual_order (issue_id, after_id) VALUES (?, ?)
			ON CONFLICT(issue_id) DO UPDATE SET after_id = excluded.after_id`, issueID, after)
	}
	if err != nil {
		return fmt.Errorf("reading order of %s: %w", issueID, err)
	}
	return s.TouchSeries(seriesID)
}

// ListReadAfter returns every annual the user gave a place of its own.
func (s *Store) ListReadAfter() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT issue_id, after_id FROM annual_order`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPairs(rows)
}

func scanPairs(rows *sql.Rows) (map[string]string, error) {
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func scanSeries(rows *sql.Rows) ([]Series, error) {
	var list []Series
	for rows.Next() {
		sr, err := scanSeriesRow(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, sr)
	}
	return list, rows.Err()
}

func annualParentsTx(tx *sql.Tx) (map[string]string, error) {
	rows, err := tx.Query(`SELECT annual_id, parent_id FROM series_annuals WHERE COALESCE(parent_id, '') <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, parent string
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, err
		}
		out[id] = parent
	}
	return out, rows.Err()
}

// SeriesReading is how far along a series is: how many of its comics are
// finished, and whether one is partly read.
type SeriesReading struct {
	Read    int
	Started bool
}

// SeriesReadings gives it for each series, its annuals included; a series that
// nobody opened isn't in it.
func (s *Store) SeriesReadings() (map[string]SeriesReading, error) {
	rows, err := s.db.Query(`SELECT COALESCE(NULLIF(a.parent_id, ''), i.series_id) AS shown,
			SUM(p.current_page >= p.total_pages),
			MAX(p.current_page > 0 AND p.current_page < p.total_pages)
		FROM reading_progress p JOIN issues i ON i.id = p.comic_id
		LEFT JOIN series_annuals a ON a.annual_id = i.series_id
		GROUP BY shown`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SeriesReading{}
	for rows.Next() {
		var id string
		var r SeriesReading
		if err := rows.Scan(&id, &r.Read, &r.Started); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// ComicPaths lists the path below its library folder of every comic, without the
// ones in a folder that is known to be away.
func (s *Store) ComicPaths() ([]string, error) {
	rows, err := s.db.Query(`SELECT i.id, COALESCE(NULLIF(i.root, ''), s.folder_path) FROM issues i JOIN series s ON s.id = i.series_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, folder string
		if err := rows.Scan(&id, &folder); err != nil {
			return nil, err
		}
		if p := idPath(id); p != "" && !FolderOffline(folder) {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// FileSizes maps the comics shown in a series, annuals kept in folders of their
// own too, to the size of their file in bytes. One not noted yet is left out.
func (s *Store) FileSizes(seriesID string) (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT id, size FROM issues WHERE size > 0 AND (series_id = ?1
		OR series_id IN (SELECT annual_id FROM series_annuals WHERE parent_id = ?1))`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var size int64
		if err := rows.Scan(&id, &size); err != nil {
			return nil, err
		}
		out[id] = size
	}
	return out, rows.Err()
}

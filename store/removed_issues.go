package store

import (
	"database/sql"
	"time"
)

// A comic can be away for one scan: its cloud was syncing, or someone was
// copying. Its match and typed details are kept for removedKeep, like those of
// a whole series, and put back when a comic is at its path again. (Its reading
// place and bookmarks never went.)

// removedIssueTables are the tables whose rows go when their issue does.
var removedIssueTables = []keptTable{
	{"issues", "id = ?"},
	{"issue_enrichment", "issue_id = ?"},
	{"issue_match", "issue_id = ?"},
	{"issue_match_before", "issue_id = ?"},
	{"issue_pick", "issue_id = ?"},
	{"issue_file_dates", "issue_id = ?"},
}

// matchedTo is what series ?1 is matched to. What a match said about an issue
// is only put back while the series still has that match.
const matchedTo = `SELECT
	COALESCE((SELECT source || ':' || volume_id FROM series_match WHERE series_id = ?1 AND volume_id <> ''), '') || ' ' ||
	COALESCE((SELECT comicvine_volume_id || ' ' || gcd_series_id FROM series_enrichment WHERE series_id = ?1), '0 0')`

// removeIssuesTx deletes issues of a series and keeps their rows.
func removeIssuesTx(tx *sql.Tx, seriesID string, ids []string, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	keep, err := rowKeeper(tx, removedIssueTables)
	if err != nil {
		return err
	}
	for _, id := range ids {
		data, err := keep(id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO removed_issues (issue_id, series_id, matched_to, removed_at, data)
			SELECT ?2, ?1, (`+matchedTo+`), ?3, ?4`, seriesID, id, now.Unix(), data); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM issues WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// restoreIssueTx puts back what was kept of a comic that is in its series again,
// or in another when that one is gone (a mixed folder that was taken apart).
// lookUp says that its match has to be found (again).
func restoreIssueTx(tx *sql.Tx, seriesID, id string) (lookUp bool, err error) {
	var data string
	var same bool
	err = tx.QueryRow(`SELECT data, matched_to = (`+matchedTo+`) FROM removed_issues
		WHERE issue_id = ?2 AND (series_id = ?1 OR NOT EXISTS (SELECT 1 FROM series WHERE id = removed_issues.series_id))`, seriesID, id).Scan(&data, &same)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	// The series can have another id by now.
	if err := tx.QueryRow(`SELECT json_set(?, '$.issues[0].series_id', ?)`, data, seriesID).Scan(&data); err != nil {
		return false, err
	}
	if err := putRowsBack(tx, removedIssueTables, data); err != nil {
		return false, err
	}
	if !same {
		if _, err := tx.Exec(`DELETE FROM issue_match WHERE issue_id = ?`, id); err != nil {
			return false, err
		}
		if err := clearIssueMatchTx(tx, `issue_id = ?`, id); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM removed_issues WHERE issue_id = ?`, id); err != nil {
		return false, err
	}
	err = tx.QueryRow(`SELECT NOT EXISTS (SELECT 1 FROM issue_enrichment WHERE issue_id = ? AND comicvine_issue_id <> 0)`, id).Scan(&lookUp)
	return lookUp, err
}

package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// keepManual returns the ON CONFLICT expression for col: the stored value when
// the user hand-edited it (listed in manual_fields), otherwise the new one.
func keepManual(table, col string) string {
	return `CASE WHEN ` + table + `.manual_fields LIKE '%"` + col + `"%' THEN ` +
		table + `.` + col + ` ELSE excluded.` + col + ` END`
}

// markManual adds cols to the row's manual_fields set. The row must exist.
func markManual(tx *sql.Tx, table, keyCol, id string, cols ...string) error {
	if len(cols) == 0 {
		return nil
	}
	var raw string
	if err := tx.QueryRow(`SELECT manual_fields FROM `+table+` WHERE `+keyCol+` = ?`, id).Scan(&raw); err != nil {
		return err
	}
	var set []string
	_ = json.Unmarshal([]byte(raw), &set) // bad JSON -> start fresh
	for _, c := range cols {
		found := false
		for _, have := range set {
			if have == c {
				found = true
				break
			}
		}
		if !found {
			set = append(set, c)
		}
	}
	out, err := json.Marshal(set)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE `+table+` SET manual_fields = ? WHERE `+keyCol+` = ?`, string(out), id)
	return err
}

// notTyped is whether nobody typed col, not even emptied it, of the comic in a
// statement on issues.
func notTyped(col string) string {
	return `NOT EXISTS (SELECT 1 FROM issue_enrichment e WHERE e.issue_id = issues.id AND e.manual_fields LIKE '%"` + col + `"%')`
}

// YearTyped is whether someone typed the year a series began.
func (s *Store) YearTyped(seriesID string) (bool, error) {
	var typed bool
	err := s.db.QueryRow(`SELECT manual_fields LIKE '%"start_year"%' AND start_year > 0 FROM series_enrichment WHERE series_id = ?`, seriesID).Scan(&typed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return typed, err
}

// GenresTyped is whether someone typed a series' genres.
func (s *Store) GenresTyped(seriesID string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	typed, err := typedInTx(tx, seriesID)
	return err == nil && typed("genres"), err
}

// noteTyped fills in manual_fields for rows made by typing before the columns
// were noted, so that a match keeps what was typed. Which of the credits and
// genres were typed isn't known, so both count.
func noteTyped(db *sql.DB) error {
	_, err := db.Exec(`UPDATE series_enrichment SET manual_fields = '["creators","genres"' ||
		CASE WHEN description != '' THEN ',"description"' ELSE '' END ||
		CASE WHEN publisher != '' THEN ',"publisher"' ELSE '' END ||
		CASE WHEN start_year != 0 THEN ',"start_year"' ELSE '' END || ']'
		WHERE status = 'manual' AND manual_fields IN ('', '[]')`)
	return err
}

// typedInTx tells which series_enrichment columns of a series someone typed in.
// "creators" is its writer and artist together, for either of which it answers
// yes too.
func typedInTx(tx *sql.Tx, seriesID string) (func(col string) bool, error) {
	var raw, status string
	err := tx.QueryRow(`SELECT manual_fields, status FROM series_enrichment WHERE series_id = ?`, seriesID).Scan(&raw, &status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var set []string
	_ = json.Unmarshal([]byte(raw), &set)
	// Only typing makes a row "manual"; before columns were noted, it could
	// have been any.
	any := status == "manual" && len(set) == 0
	return func(col string) bool {
		return any || slices.Contains(set, col) || (col == "writer" || col == "penciller") && slices.Contains(set, "creators")
	}, nil
}

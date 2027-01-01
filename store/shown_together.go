package store

import (
	"database/sql"
	"errors"
)

// Two folders that are one series: someone said so. As with annuals, only where
// the comics are shown changes. Each folder keeps its own series row, with its
// match, its details and its files, and the comics keep their ids and places, so
// that taking the two apart again leaves nothing behind. (JoinSeries, which scans
// use, makes one row of two and can't be taken back.)

// ErrCantJoin is why ShowTogether refuses a pair.
var ErrCantJoin = errors.New("these two series can't be joined")

// ShowTogether shows the comics of series id as part of series into. What was
// shown inside id goes along.
func (s *Store) ShowTogether(id, into string) error {
	if id == into {
		return ErrCantJoin
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ok bool
	// One level only: neither is shown inside another, or hidden.
	if err := tx.QueryRow(`SELECT COUNT(*) = 2 FROM series WHERE id IN (?1, ?2) AND hidden = 0
		AND id NOT IN (SELECT annual_id FROM series_annuals WHERE COALESCE(parent_id, '') <> '')`, id, into).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrCantJoin
	}
	// Of what goes along, what came with an earlier joined series still goes by it.
	if _, err := tx.Exec(`UPDATE series_annuals SET through_id = CASE through_id WHEN '' THEN ?1 ELSE through_id END, parent_id = ?2
		WHERE parent_id = ?1`, id, into); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO series_annuals (annual_id, parent_id, set_by, joined) VALUES (?1, ?2, 'user', 1)
		ON CONFLICT(annual_id) DO UPDATE SET parent_id = excluded.parent_id, through_id = '',
			joined = CASE series_annuals.set_by WHEN 'user' THEN 2 ELSE 1 END, set_by = 'user'`, id, into); err != nil {
		return err
	}
	if err := touchTx(tx, id, into); err != nil {
		return err
	}
	if err := touchListsTx(tx, id, into); err != nil {
		return err
	}
	return tx.Commit()
}

// ShowApart makes a series that was joined to another one of its own again, with
// what it brought along. The next LinkAnnuals looks at the rest.
func (s *Store) ShowApart(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var from string
	var joined int
	if err := tx.QueryRow(`SELECT COALESCE(parent_id, ''), joined FROM series_annuals WHERE annual_id = ? AND joined > 0`, id).Scan(&from, &joined); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	// Also what came along with a series that came along.
	if _, err := tx.Exec(`WITH RECURSIVE along(id) AS (
			SELECT annual_id FROM series_annuals WHERE through_id = ?1 AND parent_id = ?2
			UNION SELECT a.annual_id FROM series_annuals a JOIN along ON a.through_id = along.id WHERE a.parent_id = ?2)
		UPDATE series_annuals SET parent_id = ?1, through_id = CASE through_id WHEN ?1 THEN '' ELSE through_id END
		WHERE annual_id IN (SELECT id FROM along)`, id, from); err != nil {
		return err
	}
	q := `DELETE FROM series_annuals WHERE annual_id = ?`
	if joined == 2 {
		q = `UPDATE series_annuals SET parent_id = NULL, joined = 0 WHERE annual_id = ?`
	}
	if _, err := tx.Exec(q, id); err != nil {
		return err
	}
	// A cover picked from the comics that leave goes too.
	if _, err := tx.Exec(`UPDATE series SET chosen_cover = '' WHERE id = ?1 AND chosen_cover IN (SELECT id FROM issues
		WHERE series_id = ?2 OR series_id IN (SELECT annual_id FROM series_annuals WHERE parent_id = ?2))`, from, id); err != nil {
		return err
	}
	if err := touchTx(tx, id, from); err != nil {
		return err
	}
	if err := touchListsTx(tx, id, from); err != nil {
		return err
	}
	return tx.Commit()
}

// JoinedTo lists the series that were joined to this one.
func (s *Store) JoinedTo(id string) ([]string, error) {
	return s.listIDs(`SELECT annual_id FROM series_annuals WHERE parent_id = ? AND joined > 0 ORDER BY annual_id`, id)
}

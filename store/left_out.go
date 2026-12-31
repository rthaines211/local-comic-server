package store

// Comics that a scan found and didn't list, because LCS already lists them from
// another file. Kept so that LCS can say why one isn't in the library, also after
// a restart (server/why_not_listed.go).
const leftOutSchema = `
	CREATE TABLE IF NOT EXISTS left_out (
		path    TEXT PRIMARY KEY,
		why     TEXT NOT NULL,
		instead TEXT NOT NULL DEFAULT ''
	);`

// LeftOut is a comic, or a folder of comics, that isn't listed. Instead is the
// file or folder that is.
type LeftOut struct{ Path, Why, Instead string }

// SaveLeftOut replaces what the last scan left out. What is in a folder that this
// scan couldn't go by stays (kept says so).
func (s *Store) SaveLeftOut(list []LeftOut, kept func(path string) bool) error {
	was, err := s.ListLeftOut()
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, l := range was {
		if kept(l.Path) {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM left_out WHERE path = ?`, l.Path); err != nil {
			return err
		}
	}
	for _, l := range list {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO left_out (path, why, instead) VALUES (?, ?, ?)`, l.Path, l.Why, l.Instead); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListLeftOut is what the last scan left out, by path.
func (s *Store) ListLeftOut() ([]LeftOut, error) {
	rows, err := s.db.Query(`SELECT path, why, instead FROM left_out ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LeftOut
	for rows.Next() {
		var l LeftOut
		if err := rows.Scan(&l.Path, &l.Why, &l.Instead); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

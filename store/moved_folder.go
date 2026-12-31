package store

import "path/filepath"

// MoveLibraryFolder notes that the library folder from is at to now: the user
// renamed or moved it, or renamed its drive. Ids are relative to the library
// folder, so only the paths change, and no scan has to read the comics again.
// It does nothing when the library has series in to already; a scan then sorts
// out what is what.
func (s *Store) MoveLibraryFolder(from, to string) error {
	from, to = filepath.Clean(from), filepath.Clean(to)
	if from == to {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	where := func(col string) string {
		return `(` + col + ` = ?1 OR substr(` + col + `, 1, length(?1) + 1) = ?1 || '/')`
	}
	var there int
	// A folder renamed to one inside itself, or the other way round, has its own
	// series in both.
	if !within(to, from) && !within(from, to) {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM series WHERE `+where("folder_path"), to).Scan(&there); err != nil {
			return err
		}
	}
	if there > 0 {
		return nil
	}
	for _, t := range []struct{ table, col, also string }{
		{"series", "folder_path", ", updated_at = CURRENT_TIMESTAMP"}, // devices show the path
		{"issues", "root", ""},
		{"inner_mounts", "path", ""},
		{"aliases", "path", ""},
		{"aliases", "target", ""},
	} {
		if _, err := tx.Exec(`UPDATE OR IGNORE `+t.table+` SET `+t.col+` = ?2 || substr(`+t.col+`, length(?1) + 1)`+t.also+
			` WHERE `+where(t.col), from, to); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.aliases.Store(nil) // read again
	return nil
}

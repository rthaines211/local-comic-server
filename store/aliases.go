package store

import (
	"maps"
	"path/filepath"
	"slices"
)

// Finder aliases to folders of comics. An alias is a file, not a link: nothing
// can be opened through it. So the folder it leads to counts as a library folder
// of its own, for as long as the alias is there. Kept here, so that its series
// stay while its drive is away.
const aliasesSchema = `
	CREATE TABLE IF NOT EXISTS aliases (
		path   TEXT PRIMARY KEY,
		target TEXT NOT NULL
	);`

// Aliases is where each alias that a scan followed leads, by the alias' path.
// Don't change it.
func (s *Store) Aliases() (map[string]string, error) {
	if m := s.aliases.Load(); m != nil {
		return *m, nil
	}
	rows, err := s.db.Query(`SELECT path, target FROM aliases`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var path, target string
		if err := rows.Scan(&path, &target); err != nil {
			return nil, err
		}
		m[path] = target
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.aliases.Store(&m)
	return m, nil
}

// SaveAliases replaces them. UseLibraryRoots then has them count.
func (s *Store) SaveAliases(m map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM aliases`); err != nil {
		return err
	}
	for path, target := range m {
		if _, err := tx.Exec(`INSERT INTO aliases (path, target) VALUES (?, ?)`, path, target); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	m = maps.Clone(m)
	s.aliases.Store(&m)
	return nil
}

// WithAliases is dirs, the folders the user chose, and the ones that aliases in
// them lead to. One that holds a chosen folder is left out: it would swallow it.
func (s *Store) WithAliases(dirs []string) []string {
	m, err := s.Aliases()
	if err != nil || len(m) == 0 {
		return dirs
	}
	out := slices.Clone(dirs)
	for _, target := range slices.Sorted(maps.Values(m)) {
		if !slices.Contains(out, target) && !slices.ContainsFunc(dirs, func(d string) bool { return within(filepath.Clean(d), target) }) {
			out = append(out, target)
		}
	}
	return out
}

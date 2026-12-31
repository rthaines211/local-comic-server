package store

import (
	"path/filepath"
	"slices"
	"testing"
)

// A comic whose id changes (renamed, moved, turned into a CBZ) takes everything
// along. A table that is about comics and isn't in comicIDTables stops that, and
// with it every scan that finds such a comic: "FOREIGN KEY constraint failed".
func TestEveryTableOfComicsMovesWithThem(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "gutter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.db.Query(`SELECT m.name, f."from" FROM sqlite_master m, pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' AND f."table" = 'issues'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var c struct{ table, col string }
		if err := rows.Scan(&c.table, &c.col); err != nil {
			t.Fatal(err)
		}
		if n++; !slices.Contains(comicIDTables, c) {
			t.Errorf("%s.%s isn't in comicIDTables", c.table, c.col)
		}
	}
	if err := rows.Err(); err != nil || n < 5 {
		t.Errorf("%v, %d tables", err, n)
	}
}

func TestCheckedComicCanBeRenamed(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "gutter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{
		`INSERT INTO series (id, name, folder_path) VALUES ('s', 'S', '/c/S')`,
		`INSERT INTO issues (id, series_id, filename, number) VALUES ('a', 's', 'a.cbr', '1'), ('b', 's', 'b.cbr', '2')`,
		`INSERT INTO page_checks (issue_id, size, mtime, checked_at) VALUES ('a', 1, 1, 1), ('b', 1, 1, 1)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MigrateComicIDFull("a", "a2", "a2.cbr"); err != nil {
		t.Errorf("renamed: %v", err)
	}
	if err := s.TakeOverComics([]ComicTakeover{{Old: "b", New: "b2", Filename: "b.cbz"}}); err != nil {
		t.Errorf("another file: %v", err)
	}
	var kept, stale int
	if err := s.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE issue_id = 'a2'), COUNT(*) FILTER (WHERE issue_id <> 'a2') FROM page_checks`).Scan(&kept, &stale); err != nil || kept != 1 || stale != 0 {
		t.Errorf("%v: %d checks went along, %d are left of files that are gone", err, kept, stale)
	}
}

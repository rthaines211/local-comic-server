package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func copiesIn(t *testing.T, dbPath string) []string {
	t.Helper()
	names := []string{}
	entries, _ := os.ReadDir(filepath.Join(filepath.Dir(dbPath), updateBackupDir))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// startAs opens the library as another build would, without migrating.
func startAs(t *testing.T, dbPath, build string, now time.Time) (string, error) {
	t.Helper()
	db, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	path, copyErr, err := backupBeforeUpdate(db, dbPath, build, now)
	if err != nil {
		t.Fatal(err)
	}
	return path, copyErr
}

var day = time.Date(2027, 1, 1, 9, 0, 0, 0, time.Local)

func TestNewLibraryAndSameBuildMakeNoCopy(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gutter.db")
	for range 2 {
		s, err := NewStore(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	if got := copiesIn(t, dbPath); len(got) != 0 {
		t.Fatalf("copies = %v, want none", got)
	}
}

// A library from before this feature: NewStore copies it as it was, with what
// is still only in the -wal file, and then changes the original.
func TestUpdateCopiesTheOldLibraryFirst(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gutter.db")
	old, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL&_wal_autocheckpoint=0")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close() // still open, so nothing moves out of the -wal file
	for _, q := range []string{
		`CREATE TABLE reading_progress (comic_id TEXT PRIMARY KEY, current_page INTEGER NOT NULL,
			total_pages INTEGER NOT NULL, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`INSERT INTO reading_progress (comic_id, current_page, total_pages) VALUES ('saga', 7, 22)`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dbPath, 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	names := copiesIn(t, dbPath)
	if len(names) != 1 {
		t.Fatalf("copies = %v, want one", names)
	}
	path := filepath.Join(filepath.Dir(dbPath), updateBackupDir, names[0])
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("copy's mode = %v, want the library's 0600", info.Mode().Perm())
	}
	c, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var page, tables, readAt int
	if err := c.QueryRow(`SELECT current_page FROM reading_progress WHERE comic_id='saga'`).Scan(&page); err != nil || page != 7 {
		t.Fatalf("page in the copy = %d, %v, want 7", page, err)
	}
	c.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table'`).Scan(&tables)
	c.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('reading_progress') WHERE name='read_at'`).Scan(&readAt)
	if tables != 1 || readAt != 0 {
		t.Errorf("the copy was already changed: %d tables, read_at %d", tables, readAt)
	}
}

func TestLastThreeCopiesAreKept(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gutter.db")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	dir := filepath.Join(filepath.Dir(dbPath), updateBackupDir)
	os.MkdirAll(dir, 0o755)
	mine := []string{"gutter-20270101-030000.db", "gutter-before-update-keep-me.db"}
	for _, n := range mine {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}

	for i, build := range []string{"a", "b", "c", "d", "e"} {
		if path, copyErr := startAs(t, dbPath, build, day.AddDate(0, 0, i)); path == "" || copyErr != nil {
			t.Fatalf("build %s: %q, %v", build, path, copyErr)
		}
	}
	want := []string{mine[0], "gutter-before-update-2027-01-03-090000.db",
		"gutter-before-update-2027-01-04-090000.db", "gutter-before-update-2027-01-05-090000.db", mine[1]}
	if got := copiesIn(t, dbPath); !reflect.DeepEqual(got, want) {
		t.Fatalf("copies = %v\nwant %v", got, want)
	}

	// The clock was set back: the copy just made stays, whatever its date.
	path, _ := startAs(t, dbPath, "f", day.AddDate(-5, 0, 0))
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the newest copy was removed: %v", err)
	}
	if got := copiesIn(t, dbPath); len(got) != updateBackupKeep+len(mine) {
		t.Fatalf("copies = %v", got)
	}
}

// An update that fails after the copy is started again and again by the Mac
// app; that must not replace the copy with later ones.
func TestRestartsAfterAFailedUpdateMakeOneCopy(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gutter.db")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	for i := range 5 {
		startAs(t, dbPath, "broken", day.Add(time.Duration(i)*time.Minute))
	}
	if got := copiesIn(t, dbPath); len(got) != 1 {
		t.Fatalf("copies = %v, want one", got)
	}
}

func TestCopyThatCantBeMadeDoesNotStopTheStart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gutter.db")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	// A file where the folder goes.
	if err := os.WriteFile(filepath.Join(filepath.Dir(dbPath), updateBackupDir), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if path, copyErr := startAs(t, dbPath, "next", day); path != "" || copyErr == nil {
		t.Fatalf("got %q, %v, want an error to log", path, copyErr)
	}
}

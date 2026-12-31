package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// byNewer turns a closed library into one that a newer LCS used last.
func byNewer(t *testing.T, dbPath string) {
	t.Helper()
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		fmt.Sprintf(`PRAGMA user_version = %d`, libraryFormat+1),
		`UPDATE last_version SET version = '9.1.0'`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
}

func TestNewerLibraryIsLeftAlone(t *testing.T) {
	dbPath, _ := libraryWithCopy(t)
	byNewer(t, dbPath)
	dir := filepath.Dir(dbPath)
	before := readFile(t, dbPath)
	copies, _ := os.ReadDir(filepath.Join(dir, updateBackupDir))

	var newer NewerLibrary
	if err := CheckFormat(dbPath); !errors.As(err, &newer) || newer.Version != "9.1.0" {
		t.Errorf("CheckFormat = %v", err)
	}
	if s, err := NewStore(dbPath); !errors.As(err, &newer) {
		s.Close()
		t.Fatalf("NewStore = %v", err)
	}
	if !bytes.Equal(before, readFile(t, dbPath)) {
		t.Error("the library changed")
	}
	if fi, err := os.Stat(dbPath + "-wal"); err == nil && fi.Size() > 0 {
		t.Error("something was written beside the library")
	}
	if now, _ := os.ReadDir(filepath.Join(dir, updateBackupDir)); len(now) != len(copies) {
		t.Errorf("%d copies, were %d", len(now), len(copies))
	}
}

func TestLibrarySaysWhichLCSUsesIt(t *testing.T) {
	t.Cleanup(func() { ProgramVersion = "dev" })
	dbPath := filepath.Join(t.TempDir(), "gutter.db")
	for _, version := range []string{"1.4.0", "1.4.1", "1.4.1"} {
		ProgramVersion = version
		s, err := NewStore(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		var said string
		var format int
		s.db.QueryRow(`SELECT version FROM last_version`).Scan(&said)
		s.db.QueryRow(`PRAGMA user_version`).Scan(&format)
		if said != version || format != libraryFormat {
			t.Errorf("version %q, format %d", said, format)
		}
		s.Close()
	}
}

// After going back a version the newer one's copies are still there.
func TestDamagedLibraryPassesOverNewerCopies(t *testing.T) {
	dbPath, older := libraryWithCopy(t)
	newer := filepath.Join(filepath.Dir(older), "gutter-nightly-2026-12-31.db")
	if err := copyFile(older, newer); err != nil {
		t.Fatal(err)
	}
	byNewer(t, newer)
	os.WriteFile(dbPath, []byte("damaged beyond reading, and more bytes"), 0o600)
	r, err := RecoverLibrary(dbPath, day)
	if err != nil || r == nil || r.Copy != older {
		t.Fatalf("recovery = %+v, %v, want the copy %s", r, err, older)
	}
}

// Going back: an older LCS takes a copy from before the update, also when a newer
// one put it back.
func TestRestoringKeepsTheNumberOfTheBackup(t *testing.T) {
	dbPath, backup := libraryWithCopy(t)
	s, err := NewStore(backup)
	if err != nil {
		t.Fatal(err)
	}
	s.db.Exec(`PRAGMA user_version = 0; DROP TABLE last_version`)
	s.Close()
	if _, err := RestoreLibrary(dbPath, backup, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	s, err = openStore(dbPath, false)
	if err != nil {
		t.Fatal(err)
	}
	format := -1
	if s.db.QueryRow(`PRAGMA user_version`).Scan(&format); format != 0 {
		t.Errorf("format = %d", format)
	}
	s.Close()
	byNewer(t, backup)
	if _, err := RestoreLibrary(dbPath, backup, true, time.Now()); !errors.As(err, new(NewerLibrary)) {
		t.Errorf("a newer backup: %v", err)
	}
}

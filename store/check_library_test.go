package store

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// damageInUse writes rubbish into a library file that a Store has open.
func damageInUse(t *testing.T, s *Store, dbPath string) {
	t.Helper()
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(dbPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, _ := f.Stat()
	if _, err := f.WriteAt([]byte(strings.Repeat("rubbish ", 4096)), fi.Size()/2/4096*4096); err != nil {
		t.Fatal(err)
	}
}

func TestDamageIsToldWhileAGoodCopyExists(t *testing.T) {
	dbPath, _ := libraryWithCopy(t)
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	good := copiesIn(t, dbPath)
	night := time.Date(2027, 1, 2, 4, 0, 0, 0, time.Local)
	damageInUse(t, s, dbPath)
	if _, err := s.copyTonight(dbPath, night); err == nil {
		t.Fatal("the damage wasn't seen")
	}
	ns, err := s.Notices()
	if err != nil || len(ns) != 1 || ns[0].Kind != NoticeDamage || !strings.Contains(ns[0].Text, "Restart the server") {
		t.Fatalf("%+v %v", ns, err)
	}
	if got := copiesIn(t, dbPath); fmt.Sprint(got) != fmt.Sprint(good) {
		t.Errorf("copies %v, were %v", got, good)
	}
	// Read, it stays away that night and is back the next.
	s.ForgetNotice(ns[0].ID)
	if _, err := s.copyTonight(dbPath, night.Add(time.Hour)); err != nil {
		t.Errorf("told twice in a night: %v", err)
	}
	if ns, _ := s.Notices(); len(ns) != 0 {
		t.Errorf("%+v", ns)
	}
	if _, err := s.copyTonight(dbPath, night.AddDate(0, 0, 1)); err == nil {
		t.Error("not told the next night")
	}
	// And a restart does what the notice says.
	s.Close()
	r, err := RecoverLibrary(dbPath, night)
	if err != nil || r == nil || r.Copy == "" {
		t.Fatalf("%+v %v", r, err)
	}
	if damage := libraryDamage(dbPath); damage != "" {
		t.Error(damage)
	}
}

func TestADamagedIndexIsMadeAgain(t *testing.T) {
	s, dbPath := usedLibrary(t)
	defer s.Close()
	for _, stmt := range []string{
		`CREATE TABLE things (name TEXT)`, `CREATE INDEX by_name ON things (name)`, `INSERT INTO things VALUES ('a')`,
		`CREATE TABLE put_by AS SELECT * FROM sqlite_master WHERE name = 'by_name'`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	// A row that is added while the index is out of the list doesn't get into it.
	s.db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`PRAGMA writable_schema = ON`, `DELETE FROM sqlite_master WHERE name = 'by_name'`, `PRAGMA writable_schema = RESET`,
		`INSERT INTO things VALUES ('b')`,
		`PRAGMA writable_schema = ON`, `INSERT INTO sqlite_master SELECT * FROM put_by`, `PRAGMA writable_schema = RESET`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if got := brokenIndexes(dbPath); fmt.Sprint(got) != "[by_name]" {
		t.Fatalf("broken: %v", got)
	}
	if damage := s.checkLibrary(dbPath, time.Now()); damage != "" {
		t.Error(damage)
	}
	if got := brokenIndexes(dbPath); len(got) != 0 {
		t.Errorf("still broken: %v", got)
	}
}

func TestFinishLeavesOneFile(t *testing.T) {
	s, dbPath := usedLibrary(t)
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO bookmarks (comic_id, page_num, note) VALUES ('c', 1, 'saved')`); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(20 * time.Millisecond); err != ErrStillInUse {
		t.Fatalf("while something is saved: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dbPath + "-wal"); !os.IsNotExist(err) {
		t.Errorf("-wal: %v", err)
	}
	alone := t.TempDir() + "/alone.db"
	if err := os.WriteFile(alone, readFile(t, dbPath), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := NewStore(alone)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var note string
	if err := c.db.QueryRow(`SELECT note FROM bookmarks`).Scan(&note); err != nil || note != "saved" {
		t.Errorf("%q %v", note, err)
	}
}

// Whoever closes last may leave the -wal file as it is, because another was
// closing too. The library is one file all the same.
func TestFinishTidiesAfterAnotherConnection(t *testing.T) {
	path := t.TempDir() + "/gutter.db"
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := s.AddPipelinePending("a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		t.Errorf("%d bytes are in the -wal file", fi.Size())
	}
}

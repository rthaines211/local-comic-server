package store

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func usedLibrary(t *testing.T) (*Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "my library", "gutter.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.db.Exec(`INSERT INTO reading_progress (comic_id, current_page, total_pages) VALUES ('saga', 7, 22)`); err != nil {
		t.Fatal(err)
	}
	return s, dbPath
}

func TestNightlyCopiesKeepSevenAndLeaveUpdatesAlone(t *testing.T) {
	s, dbPath := usedLibrary(t)
	for i := range 4 { // more updates than are kept
		startAs(t, dbPath, string(rune('a'+i)), day.AddDate(0, 0, i))
	}
	updates := copiesIn(t, dbPath)
	if len(updates) != updateBackupKeep {
		t.Fatalf("copies = %v", updates)
	}
	for i := range 10 {
		for _, hour := range []int{0, 2, 3, 4, 23} { // one a day, from 3 on
			night := time.Date(2027, 2, 1+i, hour, 30, 0, 0, time.Local)
			path, err := s.copyTonight(dbPath, night)
			if err != nil || (path != "") != (hour == 3) {
				t.Fatalf("%v: %q, %v", night, path, err)
			}
		}
	}
	var want []string
	want = append(want, updates...)
	for _, d := range []string{"04", "05", "06", "07", "08", "09", "10"} {
		want = append(want, "gutter-nightly-2027-02-"+d+".db")
	}
	if got := copiesIn(t, dbPath); !reflect.DeepEqual(got, want) {
		t.Fatalf("copies = %v\nwant %v", got, want)
	}
	// And a later update leaves the nightly ones alone.
	startAs(t, dbPath, "z", day.AddDate(0, 3, 0))
	nightly := 0
	for _, n := range copiesIn(t, dbPath) {
		if strings.Contains(n, "-nightly-") {
			nightly++
		}
	}
	if nightly != nightlyKeep {
		t.Fatalf("%d nightly copies after an update, want %d", nightly, nightlyKeep)
	}

	c, err := NewStore(filepath.Join(filepath.Dir(dbPath), updateBackupDir, "gutter-nightly-2027-02-10.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if p, err := c.GetProgress("saga"); err != nil || p.CurrentPage != 7 {
		t.Fatalf("progress in the copy = %+v, %v", p, err)
	}
}

func TestNightlyCopyOfAnEmptyLibraryIsNotMade(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gutter.db")
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if path, err := s.copyTonight(dbPath, day); path != "" || err != nil {
		t.Fatalf("got %q, %v", path, err)
	}
}

// A damaged library makes no copy, so the good ones stay.
func TestNightlyCopyOfADamagedLibraryPushesNothingOut(t *testing.T) {
	s, dbPath := usedLibrary(t)
	for i := range 2000 {
		if _, err := s.db.Exec(`INSERT INTO bookmarks (comic_id, page_num, note) VALUES (?, ?, ?)`, "c", i, strings.Repeat("x", 200)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.copyTonight(dbPath, day); err != nil {
		t.Fatal(err)
	}
	good := copiesIn(t, dbPath)
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	f, err := os.OpenFile(dbPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := f.Stat()
	junk := []byte(strings.Repeat("\xff", 4096))
	for at := fi.Size() / 2; at+4096 <= fi.Size(); at += 8192 {
		if _, err := f.WriteAt(junk, at/4096*4096); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	bad, err := NewStore(dbPath)
	if err != nil {
		t.Skipf("the damage stops the start: %v", err)
	}
	defer bad.Close()
	if path, err := bad.copyTonight(dbPath, day.AddDate(0, 0, 1)); err == nil {
		t.Fatalf("a damaged library was copied to %s", path)
	}
	if got := copiesIn(t, dbPath); !reflect.DeepEqual(got, good) {
		t.Fatalf("copies = %v, want %v", got, good)
	}
}

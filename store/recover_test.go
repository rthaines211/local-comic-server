package store

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// libraryWithCopy is a closed library of 300 series with a nightly copy, and
// then a newer place in "saga" and a new one in "later".
func libraryWithCopy(t *testing.T) (dbPath, copyPath string) {
	t.Helper()
	s, dbPath := usedLibrary(t)
	for i := range 300 {
		id := fmt.Sprintf("series-%03d", i)
		if err := s.UpsertSeries(Series{ID: id, Name: id, FolderPath: "/comics/" + strings.Repeat(id, 20)}); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.ServerID()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_SERVER_ID", id)
	copyPath, err = s.copyTonight(dbPath, time.Date(2026, 12, 30, 4, 0, 0, 0, time.Local))
	if err != nil || copyPath == "" {
		t.Fatalf("copy %q, %v", copyPath, err)
	}
	at := time.Now().UnixMilli()
	for _, c := range []string{"saga", "later"} {
		if err := s.UpsertProgress(Progress{ComicID: c, CurrentPage: 15, TotalPages: 22, ReadAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return dbPath, copyPath
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSoundLibraryIsLeftAlone(t *testing.T) {
	dbPath, _ := libraryWithCopy(t)
	before := readFile(t, dbPath)
	if r, err := RecoverLibrary(dbPath, day); r != nil || err != nil {
		t.Fatalf("recovery = %+v, %v", r, err)
	}
	if !bytes.Equal(before, readFile(t, dbPath)) {
		t.Error("the check changed the file")
	}
	if r, err := RecoverLibrary(filepath.Join(t.TempDir(), "new.db"), day); r != nil || err != nil {
		t.Errorf("no library yet: %+v, %v", r, err)
	}
}

func TestDamagedLibraryGoesBackToTheNewestGoodCopy(t *testing.T) {
	for _, c := range []struct {
		name   string
		damage func([]byte) []byte
		places int // that can be read from it
	}{
		{"not a database", func(b []byte) []byte { return []byte("this is not a database at all, not even close") }, 0},
		{"header gone", func(b []byte) []byte { copy(b, make([]byte, 100)); return b }, 0},
		{"cut short", func(b []byte) []byte { return b[:len(b)/2] }, -1},
		{"empty", func(b []byte) []byte { return nil }, 0},
		{"series pages gone", func(b []byte) []byte {
			// Every page with a series in it but none with a reading place.
			for off := 4096; off+4096 <= len(b); off += 4096 {
				if bytes.Contains(b[off:off+4096], []byte("series-150series-150")) {
					copy(b[off:], bytes.Repeat([]byte{0xAA}, 4096))
				}
			}
			return b
		}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			dbPath, good := libraryWithCopy(t)
			broken := c.damage(readFile(t, dbPath))
			if err := os.WriteFile(dbPath, broken, 0o600); err != nil {
				t.Fatal(err)
			}
			os.WriteFile(dbPath+"-wal", []byte("left behind"), 0o600)
			// A newer copy that is damaged too must be passed over.
			bad := filepath.Join(filepath.Dir(good), "gutter-before-update-2026-12-31-100000.db")
			if err := os.WriteFile(bad, []byte("damaged too"), 0o600); err != nil {
				t.Fatal(err)
			}
			goodBytes := readFile(t, good)

			r, err := RecoverLibrary(dbPath, day)
			if err != nil || r == nil {
				t.Fatalf("recovery = %+v, %v", r, err)
			}
			if r.Copy != good || r.CopyMade.Format("2006-01-02") != "2026-12-30" || r.Damage == "" {
				t.Errorf("recovery = %+v", r)
			}
			if !bytes.Equal(readFile(t, r.Kept), broken) || string(readFile(t, r.Kept+"-wal")) != "left behind" {
				t.Error("the damaged file wasn't kept as it was")
			}
			if !bytes.Equal(readFile(t, good), goodBytes) {
				t.Error("the good copy was changed")
			}
			os.Remove(r.Kept + "-wal") // rubbish made for this test

			s, err := NewStore(dbPath)
			if err != nil {
				t.Fatalf("the library doesn't open afterwards: %v", err)
			}
			defer s.Close()
			if n, _ := s.SeriesCount(); n != 300 {
				t.Errorf("series = %d, want 300", n)
			}
			if id, _ := s.ServerID(); id != os.Getenv("TEST_SERVER_ID") {
				t.Error("devices would take it for another server")
			}
			n, err := s.TakePlaces(r.Kept)
			if err != nil || (c.places >= 0 && n != c.places) {
				t.Fatalf("places taken = %d, %v, want %d", n, err, c.places)
			}
			want := 7
			if n == 2 {
				want = 15
			}
			if p, err := s.GetProgress("saga"); err != nil || (c.places >= 0 && p.CurrentPage != want) {
				t.Errorf("place = %+v, %v, want page %d", p, err, want)
			}
			if !bytes.Equal(readFile(t, r.Kept), broken) {
				t.Error("reading the places changed the kept file")
			}
			// The next start has nothing to do.
			if again, err := RecoverLibrary(dbPath, day); again != nil || err != nil {
				t.Errorf("second start: %+v, %v", again, err)
			}
		})
	}
}

func TestDamagedLibraryWithoutACopyStartsANewOne(t *testing.T) {
	dbPath, good := libraryWithCopy(t)
	os.Remove(good)
	os.WriteFile(dbPath, []byte("damaged beyond reading, and more bytes"), 0o600)
	r, err := RecoverLibrary(dbPath, day)
	if err != nil || r == nil || r.Copy != "" {
		t.Fatalf("recovery = %+v, %v", r, err)
	}
	if string(readFile(t, r.Kept)) != "damaged beyond reading, and more bytes" {
		t.Error("the damaged file wasn't kept")
	}
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

// An empty file without copies is how SQLite's own new library begins.
func TestEmptyFileWithoutCopiesIsANewLibrary(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gutter.db")
	os.WriteFile(dbPath, nil, 0o600)
	if r, err := RecoverLibrary(dbPath, day); r != nil || err != nil {
		t.Errorf("recovery = %+v, %v", r, err)
	}
}

// Kept files must survive the pruning of old copies.
func TestDamagedFilesAreNeverPruned(t *testing.T) {
	dbPath, _ := libraryWithCopy(t)
	os.WriteFile(dbPath, []byte("damaged beyond reading, and more bytes"), 0o600)
	r, err := RecoverLibrary(dbPath, day)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := range 12 {
		if _, err := s.copyTonight(dbPath, time.Date(2027, 2, 1+i, 4, 0, 0, 0, time.Local)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(r.Kept); err != nil {
		t.Error(err)
	}
}

func TestNoticesStayUntilRead(t *testing.T) {
	s, _ := usedLibrary(t)
	s.AddNotice(Notice{Kind: NoticeLibrary, At: time.Now(), Title: "a", Text: "b"})
	s.AddNotice(Notice{Kind: NoticeLibrary, At: time.Now().AddDate(0, -2, 0), Title: "old", Text: "b"})
	ns, err := s.Notices()
	if err != nil || len(ns) != 1 || ns[0].Title != "a" {
		t.Fatalf("notices = %+v, %v", ns, err)
	}
	if err := s.ForgetNotice(ns[0].ID); err != nil {
		t.Fatal(err)
	}
	if ns, _ := s.Notices(); len(ns) != 0 {
		t.Errorf("notices = %+v", ns)
	}
}

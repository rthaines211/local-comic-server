package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func openedLibrary(t *testing.T, path string) *store.Store {
	t.Helper()
	db, err := store.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func place(t *testing.T, db *store.Store, comic string, page int, at time.Time) {
	t.Helper()
	ms := at.UnixMilli()
	if err := db.UpsertProgress(store.Progress{ComicID: comic, CurrentPage: page, TotalPages: 30, ReadAt: &ms}); err != nil {
		t.Fatal(err)
	}
}

func pageOf(t *testing.T, db *store.Store, comic string) int {
	t.Helper()
	p, err := db.GetProgress(comic)
	if err != nil || p == nil {
		return -1
	}
	return p.CurrentPage
}

// usedLibrary has a match, a collection and two places, and a backup of that.
// After it the match and collection went and one comic was read on.
func usedLibrary(t *testing.T) (db *store.Store, dbPath, backup string, then time.Time) {
	t.Helper()
	dir := t.TempDir()
	dbPath, backup = filepath.Join(dir, "gutter.db"), filepath.Join(t.TempDir(), "My LCS #1?.lcsbackup")
	then = time.Now().Add(-time.Hour)
	db = openedLibrary(t, dbPath)
	if err := db.UpsertSeries(store.Series{ID: "saga", Name: "Saga", FolderPath: "/comics/Saga", IssueCount: 2}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertSeriesMatch(store.SeriesMatch{SeriesID: "saga", Source: store.SourceComicVine, VolumeID: "47894",
		State: store.MatchStateConfirmed, Method: "manual", UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateCollection("Favorites", "star", "red")
	if err != nil {
		t.Fatal(err)
	}
	place(t, db, "one", 4, then)
	place(t, db, "two", 7, then)
	// The server runs, as when the button is pressed.
	if said, err := runBackup(dbPath, backup, "", false, time.Now()); err != nil || !strings.Contains(said, "saved") {
		t.Fatal(said, err)
	}
	place(t, db, "one", 21, time.Now())
	place(t, db, "three", 2, time.Now())
	if err := db.DeleteCollection(int(c)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec(`DELETE FROM series_match`); err != nil {
		t.Fatal(err)
	}
	return db, dbPath, backup, then
}

func TestRestoreBringsAllBackAndLosesNoPlace(t *testing.T) {
	db, dbPath, backup, then := usedLibrary(t)

	if said, err := runBackup(dbPath, "", backup, false, time.Now()); err == nil || !strings.Contains(err.Error(), "still using") {
		t.Fatalf("restored under a running server: %q %v", said, err)
	}
	if pageOf(t, db, "one") != 21 {
		t.Fatal("the running library was changed")
	}
	db.Close()

	before, _ := os.ReadFile(backup)
	said, err := runBackup(dbPath, "", backup, false, time.Now())
	if err != nil || !strings.Contains(said, "2 newer reading places were kept") || !strings.Contains(said, "gutter-before-restore-") {
		t.Fatal(said, err)
	}
	if after, _ := os.ReadFile(backup); !bytes.Equal(before, after) {
		t.Error("the backup itself was changed")
	}
	db = openedLibrary(t, dbPath)
	if m, err := db.GetSeriesMatch("saga"); err != nil || m == nil || m.VolumeID != "47894" {
		t.Errorf("match: %+v %v", m, err)
	}
	if cs, err := db.ListCollections(); err != nil || len(cs) != 1 || cs[0].Name != "Favorites" {
		t.Errorf("collections: %+v %v", cs, err)
	}
	for comic, page := range map[string]int{"one": 21, "two": 7, "three": 2} {
		if got := pageOf(t, db, comic); got != page {
			t.Errorf("%s is on page %d, want %d", comic, got, page)
		}
	}
	if at, err := db.LastScan(); err != nil || !at.IsZero() {
		t.Errorf("no scan is due: %v %v", at, err)
	}
	if at, itsPlaces, err := db.CameBackAt(); err != nil || at.Before(then) || itsPlaces {
		t.Errorf("came back at %v, %v", at, err)
	}

	// The one it replaced is whole, and can come back the same way.
	kept, _ := filepath.Glob(filepath.Join(filepath.Dir(dbPath), "db-backups", "gutter-before-restore-*.db"))
	if len(kept) != 1 {
		t.Fatalf("kept %v", kept)
	}
	db.Close()
	if said, err := runBackup(dbPath, "", kept[0], true, time.Now().Add(time.Second)); err != nil {
		t.Fatal(said, err)
	}
	db = openedLibrary(t, dbPath)
	if cs, _ := db.ListCollections(); len(cs) != 0 {
		t.Errorf("collections after going forward again: %+v", cs)
	}
	if kept, _ := filepath.Glob(filepath.Join(filepath.Dir(dbPath), "db-backups", "gutter-before-restore-*.db")); len(kept) != 2 {
		t.Errorf("kept %v", kept)
	}
}

func TestRestoreWithTheBackupsPlaces(t *testing.T) {
	db, dbPath, backup, _ := usedLibrary(t)
	db.Close()
	if said, err := runBackup(dbPath, "", backup, true, time.Now()); err != nil {
		t.Fatal(said, err)
	}
	db = openedLibrary(t, dbPath)
	if a, b := pageOf(t, db, "one"), pageOf(t, db, "three"); a != 4 || b != -1 {
		t.Errorf("pages %d and %d", a, b)
	}
}

func TestRestoreOnAnotherMacAndOverADamagedLibrary(t *testing.T) {
	db, _, backup, _ := usedLibrary(t)
	id, _ := db.ServerID()
	for _, damaged := range []bool{false, true} {
		dbPath := filepath.Join(t.TempDir(), "gutter.db")
		if damaged {
			os.WriteFile(dbPath, bytes.Repeat([]byte("rubbish "), 4096), 0o600)
		}
		said, err := runBackup(dbPath, "", backup, false, time.Now())
		if err != nil || strings.Contains(said, "damaged") != damaged {
			t.Fatal(said, err)
		}
		other := openedLibrary(t, dbPath)
		if got, _ := other.ServerID(); got != id || pageOf(t, other, "two") != 7 {
			t.Errorf("damaged %v: not the same library: %s", damaged, got)
		}
	}
}

func TestBadBackupsChangeNothing(t *testing.T) {
	db, dbPath, backup, _ := usedLibrary(t)
	db.Close()
	good, _ := os.ReadFile(backup)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, data, 0o600)
		return p
	}
	other := filepath.Join(dir, "other.db")
	o := openedLibrary(t, other)
	if _, err := o.DB().Exec(`DROP TABLE issues`); err != nil {
		t.Fatal(err)
	}
	o.Close()
	hole := bytes.Clone(good)
	for i := 4096; i < 5*4096; i++ {
		hole[i] = 0xAA
	}
	library, _ := os.ReadFile(dbPath)
	for _, c := range []struct{ file, says string }{
		{write("a comic.cbz", []byte("PK\x03\x04 and so on")), "isn't an LCS backup"},
		{write("empty.db", nil), "isn't an LCS backup"},
		{write("cut.db", good[:len(good)/2]), "damaged"},
		{write("hole.db", hole), "damaged"},
		{other, "isn't an LCS backup"},
		{filepath.Join(dir, "gone.db"), "isn't there"},
		{dbPath, "uses now"},
	} {
		said, err := runBackup(dbPath, "", c.file, false, time.Now())
		if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "as it was") {
			t.Errorf("%s: %q %v", filepath.Base(c.file), said, err)
		}
	}
	if now, _ := os.ReadFile(dbPath); !bytes.Equal(library, now) {
		t.Error("the library changed")
	}
	if left, _ := filepath.Glob(dbPath + ".*"); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestBackupThatCantBeMadeKeepsTheOldFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := runBackup(filepath.Join(dir, "gutter.db"), filepath.Join(dir, "b"), "", false, time.Now()); err == nil || !strings.Contains(err.Error(), "no library yet") {
		t.Errorf("without a library: %v", err)
	}
	db, dbPath, backup, _ := usedLibrary(t)
	db.Close()
	good, _ := os.ReadFile(backup)
	if _, err := runBackup(dbPath, dbPath, "", false, time.Now()); err == nil {
		t.Error("backed up over the library itself")
	}
	if _, err := runBackup(dbPath, filepath.Join(dir, "no folder", "b"), "", false, time.Now()); err == nil || !strings.Contains(err.Error(), "isn't there") {
		t.Errorf("no such folder: %v", err)
	}
	os.WriteFile(dbPath, bytes.Repeat([]byte("rubbish "), 4096), 0o600)
	if _, err := runBackup(dbPath, backup, "", false, time.Now()); err == nil {
		t.Error("backed up a damaged library")
	}
	if now, _ := os.ReadFile(backup); !bytes.Equal(good, now) {
		t.Error("the backup from before is gone")
	}
}

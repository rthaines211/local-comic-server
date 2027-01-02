package gcd_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/match/gcd"
	"github.com/rthaines211/gutter-server/match/gcd/gcdtest"
	"github.com/rthaines211/gutter-server/match/localcv"
)

func TestOpenSaysWhatIsWrong(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gcd.db")
	if _, err := gcd.Open(path); !errors.Is(err, localcv.ErrMissing) {
		t.Errorf("no file: %v", err)
	}
	if err := os.WriteFile(path, []byte("a text, and no database at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gcd.Open(path); !errors.Is(err, localcv.ErrNotData) {
		t.Errorf("a text: %v", err)
	}
}

// Another file put in its place is read without a restart, and a bad one isn't.
func TestReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gcd.db")
	put := func(name string) {
		t.Helper()
		os.Remove(path)
		db, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(gcdtest.Schema + `INSERT INTO gcd_series(id,name,year_began,country_id,language_id) VALUES (1,'` + name + `',2012,225,25)`); err != nil {
			t.Fatal(err)
		}
	}
	put("Saga")
	d, err := gcd.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	is := func(want string) {
		t.Helper()
		if v, err := d.SeriesByID(1); err != nil || v.Name != want {
			t.Errorf("series = %+v %v, want %s", v, err, want)
		}
	}
	put("Batman")
	if err := d.Reopen(); err != nil {
		t.Fatal(err)
	}
	is("Batman")
	os.Remove(path)
	if err := d.Reopen(); err == nil {
		t.Error("no file is there")
	}
	is("Batman")
}

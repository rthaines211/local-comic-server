package main

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/match/gcd/gcdtest"
	"github.com/rthaines211/gutter-server/server/admin"
)

// A series has one source, and a ComicVine key's answers say more.
func TestAKeyComesBeforeTheGrandComicsDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gcd.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(gcdtest.Schema); err != nil {
		t.Fatal(err)
	}
	db.Close()

	d := matchingData{cfg: &config.Config{GCDDBPath: path}, vine: comicvine.New("key", t.TempDir())}
	defer d.close()
	if r, err := d.open(); r != nil || !errors.Is(err, admin.ErrKeyFirst) {
		t.Errorf("open = %v %v", r, err)
	}
	if f := admin.DataFileFrom(path, admin.ErrKeyFirst); f.Problem != "key_first" {
		t.Errorf("%+v", f)
	}
	d.vine = nil
	if r, err := d.open(); err != nil || !r.HasGCD() {
		t.Errorf("without a key: %v", err)
	}
	if !strings.HasSuffix(d.path(), "gcd.db") {
		t.Error(d.path())
	}
}

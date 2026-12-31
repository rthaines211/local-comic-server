package localcv

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Task 344: what is wrong with a file is known when it's opened, not at each series.
func TestOpenSaysWhyAFileIsNoUse(t *testing.T) {
	dir := t.TempDir()
	text := filepath.Join(dir, "notes.db")
	os.WriteFile(text, []byte("not a database at all, only some text that is long enough to have a header's worth of bytes in it......"), 0o644)
	empty := filepath.Join(dir, "empty.db")
	os.WriteFile(empty, nil, 0o644)
	other := filepath.Join(dir, "gutter.db")
	db, _ := sql.Open("sqlite3", other)
	if _, err := db.Exec(`CREATE TABLE series (id TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for path, want := range map[string]error{
		filepath.Join(dir, "gone.db"): ErrMissing, text: ErrNotData, empty: ErrNotData, other: ErrNotData, dir: ErrNotData,
	} {
		d, err := Open(path)
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
		if d != nil {
			d.Close()
		}
	}
}

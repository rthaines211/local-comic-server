package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/mattn/go-sqlite3"
)

func TestOnlyAColumnThatIsThereIsPassedOver(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE a (id INTEGER); INSERT INTO a VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	const add = `ALTER TABLE a ADD COLUMN n INTEGER NOT NULL DEFAULT 0`
	columns := func() (n int) {
		db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('a')`).Scan(&n)
		return n
	}

	// What comes with a column fails: the next start must find both undone.
	stop := errors.New("stop")
	if err := addColumn(db, add, func(*sql.Tx) error { return stop }); err != stop || columns() != 1 {
		t.Fatalf("%v, %d columns", err, columns())
	}
	ran := 0
	fill := func(tx *sql.Tx) error { ran++; _, err := tx.Exec(`UPDATE a SET n = 7`); return err }
	for range 2 {
		if err := addColumn(db, add, fill); err != nil {
			t.Fatal(err)
		}
	}
	if ran != 1 || columns() != 2 {
		t.Errorf("filled %d times, %d columns", ran, columns())
	}
	if err := addColumn(db, `ALTER TABLE b ADD COLUMN n INTEGER`, nil); err == nil {
		t.Error("no error for a table that isn't there")
	}
}

// A library that can't be brought up to date stops the start, instead of being
// used without a column.
func TestLibraryThatCantBeUpdatedDoesntOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gutter.db")
	st, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`DROP TABLE chapters; CREATE VIEW chapters AS SELECT id AS comic_id, 0 AS page_num FROM issues`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if st, err := NewStore(path); err == nil {
		st.Close()
		t.Fatal("opened")
	} else if !strings.Contains(err.Error(), "chapters") {
		t.Errorf("%v", err)
	}
}

func TestFullDiskSaysSo(t *testing.T) {
	err := openProblem("/x/gutter.db", "running migrations", sqlite3.Error{Code: sqlite3.ErrFull})
	if !strings.Contains(err.Error(), "is full") || !strings.Contains(err.Error(), "/x/gutter.db") {
		t.Error(err)
	}
	if err := openProblem("/x/gutter.db", "running migrations", syscall.EACCES); strings.Contains(err.Error(), "full") {
		t.Error(err)
	}
}

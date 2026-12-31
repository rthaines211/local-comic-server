package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// A library from before LCS kept track isn't all new after the update, and what
// comes next is.
func TestTrackingStartsWithAnUpdate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gutter.db")
	open := func() *Store {
		st, err := NewStore(path)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := open()
	if yes, err := st.Tracking(); err != nil || yes {
		t.Fatalf("a new library tracks: %v, %v", yes, err)
	}
	if err := st.UpsertSeries(Series{ID: "saga", Name: "Saga", FolderPath: "/c/Saga", IssueCount: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceIssues("saga", []Issue{{ID: "1", Filename: "1.cbz"}}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	// Opened again during its first scan, it is still in it.
	st = open()
	if yes, _ := st.Tracking(); yes {
		t.Error("tracks before the first scan is done")
	}
	st.Close()

	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE issues DROP COLUMN added_at`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	st = open()
	defer st.Close()
	if yes, err := st.Tracking(); err != nil || !yes {
		t.Fatalf("doesn't track after the update: %v, %v", yes, err)
	}
	now := time.Now().Truncate(time.Second)
	if err := st.ReplaceIssues("saga", []Issue{{ID: "1", Filename: "1.cbz", AddedAt: now}, {ID: "2", Filename: "2.cbz", AddedAt: now}}); err != nil {
		t.Fatal(err)
	}
	issues, err := st.ListIssues("saga")
	if err != nil || len(issues) != 2 || !issues[0].AddedAt.IsZero() || !issues[1].AddedAt.Equal(now) {
		t.Errorf("%+v, %v", issues, err)
	}
}

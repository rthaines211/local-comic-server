package store

import (
	"testing"
	"time"
)

// A table whose rows go with their series must be kept with it.
func TestRemovedTables(t *testing.T) {
	s := newTestStore(t)
	rows, err := s.db.Query(`SELECT m.name, f."table" FROM sqlite_master m, pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' AND f."table" IN ('series', 'issues') AND f.on_delete = 'CASCADE'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	kept := map[string]bool{"series_annuals": true} // in removed_annuals
	for _, r := range removedTables {
		kept[r.table] = true
	}
	n := 0
	for rows.Next() {
		var table, parent string
		if err := rows.Scan(&table, &parent); err != nil {
			t.Fatal(err)
		}
		n++
		if !kept[table] {
			t.Errorf("%s goes with its %s and isn't in removedTables", table, parent)
		}
	}
	if n < 8 {
		t.Errorf("found only %d tables", n)
	}
}

func TestRemovedSeriesIsForgottenAfterAMonth(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpsertSeries(Series{ID: "saga", Name: "Saga", FolderPath: "/lib/Saga"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := s.RemoveSeries([]string{"saga"}, now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ days, want int }{{29, 1}, {31, 0}} {
		if err := s.ForgetRemoved(now.AddDate(0, 0, c.days)); err != nil {
			t.Fatal(err)
		}
		if got, err := s.ListRemoved(); err != nil || len(got) != c.want {
			t.Errorf("after %d days: %v, %v, want %d", c.days, got, err, c.want)
		}
	}
}

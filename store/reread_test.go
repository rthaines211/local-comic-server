package store

import "testing"

func TestRereadNumbers(t *testing.T) {
	st := newTestStore(t)
	if err := st.UpsertSeries(Series{ID: "saga", Name: "Saga", FolderPath: "/c/Saga"}); err != nil {
		t.Fatal(err)
	}
	rows := []struct{ file, was, want string }{
		{"Saga.001.2012.Digital.cbz", "1.2012", "1"},
		{"Saga 25 07.06.2017.cbz", "7.06", "25"},
		{"Saga_v01_c003.cbz", "", "3"},
		{"Saga 004 2017-06-07.cbz", "", "4"},
		{"Saga 5.5.cbz", "5.5", "5.5"},
		{"Saga.006.2012.cbz", "66", "66"},         // not what the name gave
		{"Saga.007.2012.cbz", "7.2012", "7.2012"}, // typed
		{"Saga 1-6.cbz", "", ""},                  // taken out, or never there
		{"Saga 008.cbz", "", ""},                  // could be read before: taken out by hand
	}
	var issues []Issue
	for i, r := range rows {
		issues = append(issues, Issue{ID: r.file, Filename: r.file, Number: r.was, Position: i})
	}
	if err := st.ReplaceIssues("saga", issues); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO issue_enrichment (issue_id, comicvine_issue_id, enriched_at, manual_fields) VALUES ('Saga.007.2012.cbz', 3, 1, '["number"]')`); err != nil {
		t.Fatal(err)
	}
	if err := rereadNumbers(st.db); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		var got string
		if err := st.db.QueryRow(`SELECT number FROM issues WHERE id = ?`, r.file).Scan(&got); err != nil || got != r.want {
			t.Errorf("%s: %q, want %q (%v)", r.file, got, r.want, err)
		}
	}
}

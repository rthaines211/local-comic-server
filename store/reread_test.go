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

func TestRereadUnusualNumbers(t *testing.T) {
	st := newTestStore(t)
	if err := st.UpsertSeries(Series{ID: "saga", Name: "Saga", FolderPath: "/c/Saga"}); err != nil {
		t.Fatal(err)
	}
	rows := []struct{ file, was, want string }{
		{"Saga 001A.cbz", "1", "1A"},
		{"Saga 018.HU.cbz", "18", "18.HU"},
		{"Saga -1.cbz", "1", "-1"},
		{"Saga ½.cbz", "", "½"},
		{"Saga 1000000.cbz", "0", "1000000"},
		{"Saga #1,000.cbz", "1", "1000"},
		{"Saga 第03巻.cbz", "", "3"},
		{"Saga 002A.cbz", "7", "7"},   // from its details, or typed before that was noted
		{"Saga 003A.cbz", "3", "3"},   // typed
		{"Saga 004.cbz", "4", "4"},    // nothing to read
		{"Saga 005.cbz", "", ""},      // taken out by hand
		{"Saga 1000.cbz", "10", "10"}, // not what was read
	}
	var issues []Issue
	for i, r := range rows {
		issues = append(issues, Issue{ID: r.file, Filename: r.file, Number: r.was, Position: i})
	}
	if err := st.ReplaceIssues("saga", issues); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO issue_enrichment (issue_id, comicvine_issue_id, enriched_at, manual_fields) VALUES ('Saga 003A.cbz', 3, 1, '["number"]')`); err != nil {
		t.Fatal(err)
	}
	if err := rereadUnusualNumbers(st.db); err != nil {
		t.Fatal(err)
	}
	got, err := st.ListIssues("saga")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		for _, i := range got {
			if i.Filename == r.file && i.Number != r.want {
				t.Errorf("%s: %q, want %q", r.file, i.Number, r.want)
			}
		}
	}
	if got[0].Number != "-1" || got[1].Number != "½" || got[8].Number != "1000" {
		t.Errorf("order: %+v", got)
	}
}

// "Vol. 3 Issue 12" was read as collected book 3.
func TestRereadVolumeIssues(t *testing.T) {
	st := newTestStore(t)
	if err := st.UpsertSeries(Series{ID: "b", Name: "Batman", FolderPath: "/c/Batman"}); err != nil {
		t.Fatal(err)
	}
	rows := []struct{ file, was, wasFormat, want, format string }{
		{"Batman Vol. 3 Issue 12.cbz", "3", "tpb", "12", ""},
		{"Batman Vol. 3 Issue 13.cbz", "99", "tpb", "99", ""},
		{"Batman Vol. 3 Issue 14.cbz", "3", "tpb", "3", "tpb"}, // both typed
		{"Batman Vol. 3.cbz", "3", "tpb", "3", "tpb"},
	}
	var issues []Issue
	for i, r := range rows {
		issues = append(issues, Issue{ID: r.file, Filename: r.file, Number: r.was, Position: i})
	}
	if err := st.ReplaceIssues("b", issues); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, err := st.db.Exec(`UPDATE issues SET format = ? WHERE id = ?`, r.wasFormat, r.file); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.Exec(`INSERT INTO issue_enrichment (issue_id, comicvine_issue_id, enriched_at, manual_fields) VALUES (?, 3, 1, '["number","format"]')`, rows[2].file); err != nil {
		t.Fatal(err)
	}
	if err := rereadVolumeIssues(st.db); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		var got, format string
		if err := st.db.QueryRow(`SELECT number, format FROM issues WHERE id = ?`, r.file).Scan(&got, &format); err != nil || got != r.want || format != r.format {
			t.Errorf("%s: %q %q, want %q %q (%v)", r.file, got, format, r.want, r.format, err)
		}
	}
}

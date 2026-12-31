package store

import (
	"path/filepath"
	"testing"
	"time"
)

// A library from before series were looked up again: those that lack an issue's
// details are, once, and the others aren't.
func TestOldMatchesAreLookedUpOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"full", "lacks", "queued"} {
		if err := st.UpsertSeries(Series{ID: id, Name: id, FolderPath: "/" + id}); err != nil {
			t.Fatal(err)
		}
		if err := st.ReplaceIssues(id, []Issue{{ID: id + "1", Number: "1", Filename: "1.cbz"}, {ID: id + "x", Filename: "x.cbz"}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO enrichment_state (series_id, status) VALUES ('full', 'enriched'), ('lacks', 'enriched'), ('queued', 'queued')`,
		`INSERT INTO series_enrichment (series_id, comicvine_volume_id, status, enriched_at) SELECT id, 9, 'auto', 1 FROM series`,
		`INSERT INTO issue_enrichment (issue_id, comicvine_issue_id, enriched_at) VALUES ('full1', 5, 1)`,
		`ALTER TABLE enrichment_state DROP COLUMN refresh_at`,
		`ALTER TABLE enrichment_state DROP COLUMN refresh_tries`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	st.Close()

	for range 2 {
		if st, err = NewStore(path); err != nil {
			t.Fatal(err)
		}
		r, err := st.NextMatchRefresh(time.Now())
		if err != nil || r == nil || r.SeriesID != "lacks" || r.VolumeID != 9 {
			t.Fatalf("%+v, %v", r, err)
		}
		st.Close()
	}
	if st, err = NewStore(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := st.NextMatchRefresh(time.Now())
	if err := st.MatchRefreshed(r, true, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, err := st.NextMatchRefresh(time.Now().AddDate(1, 0, 0)); r != nil || err != nil {
		t.Errorf("asked again: %+v, %v", r, err)
	}

	// The matching data file decides about a series it confirmed.
	st.db.Exec(`UPDATE enrichment_state SET refresh_at = 1`)
	st.db.Exec(`INSERT INTO series_match (series_id, state, updated_at) SELECT id, 'confirmed', 1 FROM series`)
	if r, err := st.NextMatchRefresh(time.Now()); r != nil || err != nil {
		t.Errorf("%+v, %v", r, err)
	}
}

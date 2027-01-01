package match

import (
	"context"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

const chapter61 = `{"id":999001,"issue_number":"61","name":"Chapter 61","cover_date":"2026-08-01","description":"<p>They land.</p>"}`

func newerSaga(t *testing.T) (*store.Store, *Runner) {
	t.Helper()
	st, err := store.NewStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	lib := t.TempDir()
	writeCBZ(t, lib+"/Saga (2012)/Saga 061 (2026).cbz", []byte("sixty-one"))
	mustSeries(t, st, "saga", "Saga (2012)", lib+"/Saga (2012)", map[string]string{"Saga 061 (2026).cbz": "61"})
	confirmSeries(t, st, "saga", store.SourceComicVine, "49019")
	return st, NewRunner(st, newCVFixture(t, "unused"), []string{lib}, func() int64 { return 1000 })
}

func wantChapter61(t *testing.T, st *store.Store) {
	t.Helper()
	all, err := st.ListIssueEnrichmentForSeries("saga")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("details = %+v, want those of one issue", all)
	}
	for _, e := range all {
		if e.VineID != 999001 || e.Title != "Chapter 61" || e.CoverDate != "2026-08-01" || e.Summary == "" {
			t.Fatalf("issue 61 = %+v", e)
		}
	}
	e, err := st.GetSeriesEnrichment("saga")
	if err != nil || e.VolumeID != 49019 || e.Publisher != "Image" || e.StartYear != 2012 {
		t.Fatalf("series = %+v, %v", e, err)
	}
}

// An issue that came out after the data file was made gets its title and date from
// ComicVine, also when it is the only one of its series here.
func TestNewerIssueGetsItsDetails(t *testing.T) {
	st, r := newerSaga(t)
	r.SetLive(fakeCVServer(t, chapter61))
	filled, err := r.fillAndApply(context.Background(), mustGetSeries(t, st, "saga"))
	if err != nil || len(filled) != 1 {
		t.Fatalf("filled = %v, %v", filled, err)
	}
	wantChapter61(t, st)
	if filled, err := r.fillAndApply(context.Background(), mustGetSeries(t, st, "saga")); err != nil || len(filled) != 0 {
		t.Fatalf("the second time = %v, %v, want nothing", filled, err)
	}
}

// One an older LCS tied without details gets them at the next look.
func TestNewerIssueTiedBeforeGetsItsDetails(t *testing.T) {
	st, r := newerSaga(t)
	live := fakeCVServer(t, chapter61)
	r.SetLive(live)
	if res, err := r.FillConfirmed(context.Background(), mustGetSeries(t, st, "saga")); err != nil || len(res.Bound) != 1 {
		t.Fatalf("tied = %+v, %v", res, err)
	}
	r.SetLive(nil)
	if filled, err := r.fillAndApply(context.Background(), mustGetSeries(t, st, "saga")); err != nil || len(filled) != 0 {
		t.Fatalf("without a key = %v, %v", filled, err)
	}
	r.SetLive(live)
	if _, err := r.fillAndApply(context.Background(), mustGetSeries(t, st, "saga")); err != nil {
		t.Fatal(err)
	}
	wantChapter61(t, st)
}

// Someone who reads German gets the German edition, where there is one.
func TestReadingLanguagePinsTheEdition(t *testing.T) {
	for _, c := range []struct {
		folder, reads, want string
	}{
		{"Saga (2013)", "", "49019"}, // Image's of 2012 and not Panini España's
		{"Saga (2013)", "es", "70001"},
		{"Saga (2012)", "es", ""}, // either: a person says
		{"Saga (2013)", "de", "49019"},
		{"Minority Book (1999)", "es", "60001"},
	} {
		st, err := store.NewStore(t.TempDir() + "/app.db")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		st.SetReads(c.reads)
		lib := t.TempDir()
		writeCBZ(t, lib+"/"+c.folder+"/Comic 002.cbz", []byte("no-hash"))
		mustSeries(t, st, "s", c.folder, lib+"/"+c.folder, map[string]string{"Comic 002.cbz": "2"})
		s := mustGetSeries(t, st, "s")
		folder, err := st.MatchFolder(&s)
		if err != nil {
			t.Fatal(err)
		}
		r := NewRunner(st, newCVFixture(t, "unused"), []string{lib}, func() int64 { return 1 })
		if got := r.pinByName(folder, editionOf(st, &s, nil), nil, store.SourceComicVine); got != c.want {
			t.Errorf("%s for a reader of %q = %q, want %q", c.folder, c.reads, got, c.want)
		}
	}
}

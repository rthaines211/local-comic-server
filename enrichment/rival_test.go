package enrichment

import (
	"errors"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// A wrong match says nothing; one left for a person shows up in the Inbox.
func TestMatchAsksWhenAnotherOfTheNameCouldBeMeant(t *testing.T) {
	saga := []comicvine.Volume{vol(1, "Saga", 2012, 66), vol(2, "Saga", 2013, 11)}
	for _, c := range []struct {
		what string
		want Wanted
		vols []comicvine.Volume
		auto int // 0: leave it to a person
	}{
		{"no year: 90 issues and an annual, so the right one looks one short",
			Wanted{Name: "Wolverine", Issues: 91},
			[]comicvine.Volume{vol(1, "Wolverine", 1988, 189), vol(2, "Wolverine", 2003, 90)}, 0},
		{"no year: #50 to #60, and a reprint that began the year they came out",
			Wanted{Name: "The Amazing Spider-Man", Year: 2020, Issues: 11},
			[]comicvine.Volume{vol(1, "The Amazing Spider-Man", 2018, 93), vol(2, "The Amazing Spider-Man", 2020, 30)}, 0},
		{"no year, and the other has far too few issues", Wanted{Name: "Saga", Issues: 54}, saga, 1},
		{"the same with the files' year", Wanted{Name: "Saga", Year: 2012, Issues: 54}, saga, 1},
		{"the folder's year, with ComicVine well behind",
			Wanted{Name: "Transformers", Year: 2023, YearNamed: true, Issues: 20},
			[]comicvine.Volume{vol(1, "Transformers", 2023, 12), vol(2, "Transformers", 2024, 24)}, 0},
		{"two of the folder's year", Wanted{Name: "Star Wars", Year: 2015, YearNamed: true, Issues: 70},
			[]comicvine.Volume{vol(1, "Star Wars", 2015, 75), vol(2, "Star Wars", 2015, 68)}, 0},
		{"the folder's year, and the year after is short",
			Wanted{Name: "Saga", Year: 2012, YearNamed: true, Issues: 54}, saga, 1},
		{"the folder's year and a later relaunch", Wanted{Name: "Batman", Year: 2011, YearNamed: true, Issues: 52},
			[]comicvine.Volume{vol(1, "Batman", 2011, 52), vol(2, "Batman", 2016, 163)}, 1},
		{"the folder's year, and longer reprints that began the year after",
			Wanted{Name: "Batman", Year: 2011, YearNamed: true, Issues: 52},
			[]comicvine.Volume{vol(1, "Batman", 2011, 53), vol(2, "Batman", 2012, 130), vol(3, "Batman", 2012, 59), vol(4, "Batman", 2012, 54)}, 1},
		{"the same without the year in the folder's name", Wanted{Name: "Batman", Year: 2011, Issues: 52},
			[]comicvine.Volume{vol(1, "Batman", 2011, 53), vol(2, "Batman", 2012, 59)}, 0},
		{"a folder a year off, so the reprint has its year", Wanted{Name: "Batman", Year: 2012, YearNamed: true, Issues: 52},
			[]comicvine.Volume{vol(1, "Batman", 2011, 53), vol(2, "Batman", 2012, 59)}, 0},
		{"the same, and as many issues", Wanted{Name: "Batman", Year: 2012, YearNamed: true, Issues: 52},
			[]comicvine.Volume{vol(1, "Batman", 2011, 53), vol(2, "Batman", 2012, 53)}, 0},
		{"a few issues of a series, and a short reprint", Wanted{Name: "Batman", Year: 2011, YearNamed: true, Issues: 3},
			[]comicvine.Volume{vol(1, "Batman", 2011, 53), vol(2, "Batman", 2012, 5)}, 0},
		{"a collected edition of the series", Wanted{Name: "Paper Girls Vol. 2", Year: 2015, Issues: 1, Collected: true},
			[]comicvine.Volume{vol(1, "Paper Girls", 2015, 30)}, 0},
		{"a volume of collected editions", Wanted{Name: "Daredevil Omnibus", Year: 2016, Issues: 1, Collected: true},
			[]comicvine.Volume{vol(1, "Daredevil Omnibus", 2016, 2)}, 1},
	} {
		d := Match(c.want, c.vols)
		if d.Auto != (c.auto != 0) || d.Auto && d.Volume.ID != c.auto {
			t.Errorf("%s: auto = %v (%s %d), want %d", c.what, d.Auto, d.Volume.Name, d.Volume.StartYear, c.auto)
		}
		if !d.Auto && len(d.Candidates) == 0 {
			t.Errorf("%s: nothing to choose from", c.what)
		}
	}
}

func TestWorkerLeavesCollectedEditionsToAPerson(t *testing.T) {
	for _, c := range []struct{ file, status string }{
		{"Paper Girls Vol. 2 (2016).cbz", "pending_review"},
		{"Paper Girls 002.cbz", "enriched"},
	} {
		st, fake, w := newWorkerTest(t)
		seed(t, st, "pg", "Paper Girls (2015)", 0, 1)
		if err := st.ReplaceIssues("pg", []store.Issue{{ID: "pg-2", SeriesID: "pg", Filename: c.file, Number: "2"}}); err != nil {
			t.Fatal(err)
		}
		v := vol(1, "Paper Girls", 2015, 30)
		fake.searchResults["Paper Girls"] = []comicvine.Volume{v}
		fake.volumes[1] = &comicvine.VolumeDetail{Volume: v}
		if _, err := w.processOne(); err != nil {
			t.Fatal(err)
		}
		if s, err := st.GetEnrichmentState("pg"); err != nil || s.Status != c.status {
			t.Errorf("%s: %+v, %v, want %s", c.file, s, err, c.status)
		}
	}
}

// Five failures give a series up, but only failures that are its own.
func TestAnOutageNeverGivesASeriesUp(t *testing.T) {
	for _, why := range []error{comicvine.ErrKey, comicvine.ErrLimit, comicvine.ErrDown} {
		st, fake, w := newWorkerTest(t)
		seed(t, st, "saga", "Saga", 2012, 1)
		fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
		again := func() { // as if the wait were over
			t.Helper()
			if _, err := st.DB().Exec(`UPDATE enrichment_state SET last_attempt_at = 0`); err != nil {
				t.Fatal(err)
			}
		}
		fail := func(n int) {
			t.Helper()
			for range n {
				again()
				if did, err := w.processOne(); did || !errors.Is(err, why) {
					t.Fatalf("%v: did %v, err %v", why, did, err)
				}
			}
			s, err := st.GetEnrichmentState("saga")
			if err != nil || s.Status != "queued" || s.Attempts > 3 {
				t.Fatalf("%v: after %d tries %+v, %v", why, n, s, err)
			}
		}
		fake.searchErr = why
		fail(12)
		// Down again between the search and the volume.
		fake.searchErr = nil
		fake.volumeErr = why
		fail(12)

		fake.volumeErr = nil
		fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
		again()
		if did, err := w.processOne(); !did || err != nil {
			t.Fatalf("%v: back again: did %v, err %v", why, did, err)
		}
		if s, _ := st.GetEnrichmentState("saga"); s.Status != "enriched" {
			t.Errorf("%v: %+v", why, s)
		}
	}
}

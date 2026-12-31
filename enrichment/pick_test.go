package enrichment

import (
	"errors"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

func TestLookup(t *testing.T) {
	for _, c := range []struct {
		in       string
		fileYear int
		name     string
		year     int
	}{
		{"Night Courier (2019)", 0, "Night Courier", 2019},
		{"Night Courier (2019)", 2021, "Night Courier", 2019}, // an issue's own year
		{"Night Courier", 2021, "Night Courier", 2021},
		{"Night (UK) Courier  (2019) ", 0, "Night Courier", 2019},
		{"Night Courier (2019-2021)", 0, "Night Courier", 2019},
		{"Night Courier (2019-)", 2021, "Night Courier", 2019},
		{"Night Courier [2019]", 0, "Night Courier", 2019},
		{"Night Courier v2019", 0, "Night Courier", 2019},
		{"Night Courier, Vol. 1 (2019)", 0, "Night Courier", 2019},
		{"Vol. 1", 0, "Vol. 1", 0},
		{"Courier 2049", 0, "Courier 2049", 0},
		{"(2019)", 0, "(2019)", 2019},
	} {
		name, year, _ := lookup(&store.Series{Name: c.in, Year: c.fileYear})
		if name != c.name || year != c.year {
			t.Errorf("lookup(%q, %d) = %q %d, want %q %d", c.in, c.fileYear, name, year, c.name, c.year)
		}
	}
}

// The year in a folder's name tells two series of one name apart.
func TestWorkerUsesTheFoldersYear(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "nc", "Night Courier (2019)", 0, 1)
	if _, err := st.EnqueueMissingEnrichment(); err != nil {
		t.Fatal(err)
	}
	fake.searchResults["Night Courier"] = []comicvine.Volume{
		{ID: 11, Name: "Night Courier", StartYear: 1988, CountOfIssues: 4},
		{ID: 12, Name: "Night Courier", StartYear: 2019, CountOfIssues: 24},
	}
	fake.volumes[12] = &comicvine.VolumeDetail{Volume: comicvine.Volume{ID: 12, Name: "Night Courier", StartYear: 2019}}
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	if e, err := st.GetSeriesEnrichment("nc"); err != nil || e.VolumeID != 12 || e.Status != "auto" {
		t.Errorf("matched to %+v, %v", e, err)
	}
}

// slowVine lets a test act while the worker waits for ComicVine.
type slowVine struct {
	*fakeVine
	during func()
	left   int
}

func (s *slowVine) SearchVolumes(n string) ([]comicvine.Volume, error) {
	s.during()
	return s.fakeVine.SearchVolumes(n)
}
func (s *slowVine) Available(comicvine.Kind) int { return s.left }

func queued(t *testing.T, st *store.Store) {
	t.Helper()
	seed(t, st, "saga", "Saga", 2012, 1)
	if _, err := st.EnqueueMissingEnrichment(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerLeavesASeriesAPersonJustDecided(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	queued(t, st)
	fake.searchResults["Saga"] = []comicvine.Volume{{ID: 1, Name: "Saga", StartYear: 2012, CountOfIssues: 54}}
	fake.volumes[1] = &comicvine.VolumeDetail{Volume: comicvine.Volume{ID: 1, Name: "Saga"}}
	w.Client = &slowVine{fakeVine: fake, left: 100, during: func() {
		if err := w.NoMatch("saga"); err != nil {
			t.Fatal(err)
		}
	}}
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	if e, err := st.GetSeriesEnrichment("saga"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the worker matched it anyway: %+v", e)
	}
}

func TestWorkerLeavesRequestsForPeople(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	queued(t, st)
	w.Client = &slowVine{fakeVine: fake, left: peopleReserve - 1, during: func() { t.Error("the worker searched") }}
	if did, err := w.processOne(); did || err != nil {
		t.Fatalf("did %v, err %v", did, err)
	}
	if s, _ := st.GetEnrichmentState("saga"); s.Attempts != 0 {
		t.Errorf("counted as an attempt: %+v", s)
	}
	searched := false
	w.Client = &slowVine{fakeVine: fake, left: peopleReserve - 1, during: func() { searched = true }}
	if _, err := w.Search("saga"); err != nil || !searched {
		t.Errorf("a person's search: %v", err)
	}
}

func TestWorkerWaitsOnABadKeyAndTriesAgainAfterARestart(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	queued(t, st)
	fake.searchErr = comicvine.ErrKey
	if did, err := w.processOne(); did || !errors.Is(err, comicvine.ErrKey) {
		t.Fatalf("did %v, err %v", did, err)
	}
	if !errors.Is(w.Problem(), comicvine.ErrKey) {
		t.Errorf("problem = %v", w.Problem())
	}
	if err := st.ResetEnrichmentAttempts(); err != nil {
		t.Fatal(err)
	}
	fake.searchErr = nil
	if did, err := w.processOne(); !did || err != nil || w.Problem() != nil {
		t.Errorf("did %v, err %v, problem %v", did, err, w.Problem())
	}
}

func TestWorkerLeavesConfirmedAndExcludedSeries(t *testing.T) {
	for _, m := range []store.SeriesMatch{
		{State: store.MatchStateConfirmed, Source: store.SourceComicVine, VolumeID: "9"},
		{State: store.MatchStateNoMatch, Source: store.SourceComicVine, DontMatch: true},
	} {
		st, _, w := newWorkerTest(t)
		queued(t, st)
		m.SeriesID = "saga"
		if err := st.UpsertSeriesMatch(m); err != nil {
			t.Fatal(err)
		}
		if _, err := w.processOne(); err != nil {
			t.Fatal(err)
		}
		if s, _ := st.GetEnrichmentState("saga"); s.Status != "skipped" {
			t.Errorf("%s: status %s", m.State, s.Status)
		}
	}
}

package enrichment

import (
	"errors"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

func TestSearchName(t *testing.T) {
	for in, want := range map[string]string{
		"Night Courier (2019)":        "Night Courier",
		"Night Courier":               "Night Courier",
		"Night (UK) Courier  (2019) ": "Night Courier",
		"(2019)":                      "",
	} {
		if got := SearchName(in); got != want {
			t.Errorf("SearchName(%q) = %q, want %q", in, got, want)
		}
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
func (s *slowVine) Available() int { return s.left }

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
	if _, err := w.Search("saga", nil); err != nil {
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

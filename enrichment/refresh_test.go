package enrichment

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// matchedSaga is Saga matched to a volume with issue 1.
func matchedSaga(t *testing.T) (*store.Store, *fakeVine, *Worker) {
	t.Helper()
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
	fake.issues[49019] = []comicvine.Issue{{ID: 1, Number: "1", Title: "One", CoverDate: "2012-03-14"}}
	drain(t, w)
	if fake.refreshed != 0 {
		t.Fatal("a series just matched was looked up again")
	}
	return st, fake, w
}

func drain(t *testing.T, w *Worker) {
	t.Helper()
	for range 20 {
		did, err := w.processOne()
		if err != nil {
			t.Fatal(err)
		}
		if !did {
			return
		}
	}
	t.Fatal("the worker never rests")
}

func land(t *testing.T, st *store.Store, files ...store.Issue) {
	t.Helper()
	have, err := st.ListIssues("saga")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceIssues("saga", append(have, files...)); err != nil {
		t.Fatal(err)
	}
}

func issue(id, number string) store.Issue {
	return store.Issue{ID: id, SeriesID: "saga", Filename: "Saga " + number + ".cbz", Number: number, Position: 9}
}

func details(t *testing.T, st *store.Store) map[string]store.IssueEnrichment {
	t.Helper()
	m, err := st.ListIssueEnrichmentForSeries("saga")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func makeDue(t *testing.T, st *store.Store) {
	t.Helper()
	if _, err := st.DB().Exec(`UPDATE enrichment_state SET refresh_at = 1 WHERE refresh_at > 0`); err != nil {
		t.Fatal(err)
	}
}

func TestNewIssueOfAMatchedSeriesIsLookedUp(t *testing.T) {
	st, fake, w := matchedSaga(t)
	typed := "My title"
	if err := st.UpdateIssueMetadata("saga-001", store.IssueMetadataPatch{Title: &typed}); err != nil {
		t.Fatal(err)
	}
	fake.issues[49019] = []comicvine.Issue{
		{ID: 1, Number: "1", Title: "One, changed", CoverDate: "2020-01-01"},
		{ID: 6, Number: "6", Title: "Six", Summary: "They run.", CoverDate: "2012-08-15"},
		{ID: 7, Number: "7", Title: "Seven", Summary: "Seven's", CoverDate: "2012-11-01"},
	}
	land(t, st, issue("saga-006", "006"), issue("saga-007", "007"))
	seven := "Typed before the look-up"
	if err := st.UpdateIssueMetadata("saga-007", store.IssueMetadataPatch{Title: &seven}); err != nil {
		t.Fatal(err)
	}
	drain(t, w)

	d := details(t, st)
	if six := d["saga-006"]; six.Title != "Six" || six.Summary != "They run." || six.CoverDate != "2012-08-15" || six.VineID != 6 {
		t.Errorf("issue 6: %+v", six)
	}
	if one := d["saga-001"]; one.Title != typed || one.CoverDate != "2012-03-14" {
		t.Errorf("issue 1 changed: %+v", one)
	}
	if s := d["saga-007"]; s.Title != seven || s.Summary != "Seven's" || s.CoverDate != "2012-11-01" {
		t.Errorf("issue 7, whose title was typed: %+v", s)
	}
	if e, _ := st.GetSeriesEnrichment("saga"); e.Status != "auto" || e.VolumeID != 49019 {
		t.Errorf("series: %+v", e)
	}

	// The same files again are no news, and neither is one that left.
	land(t, st)
	st.ReplaceIssues("saga", []store.Issue{issue("saga-006", "006")})
	drain(t, w)
	if fake.refreshed != 1 {
		t.Errorf("asked %d times", fake.refreshed)
	}
}

// ComicVine may not have a comic on the day it lands.
func TestIssueComicVineLacksIsAskedAboutAFewTimes(t *testing.T) {
	st, fake, w := matchedSaga(t)
	land(t, st, issue("saga-006", "006"))
	drain(t, w)
	drain(t, w) // not due yet
	if fake.refreshed != 1 {
		t.Fatalf("asked %d times on the first day", fake.refreshed)
	}
	if r, _ := st.NextMatchRefresh(time.Now().AddDate(0, 0, 1).Add(time.Minute)); r == nil {
		t.Error("not asked again the next day")
	}
	fake.issues[49019] = append(fake.issues[49019], comicvine.Issue{ID: 6, Number: "6", Title: "Six"})
	makeDue(t, st)
	drain(t, w)
	if d := details(t, st)["saga-006"]; d.Title != "Six" {
		t.Errorf("%+v", d)
	}

	land(t, st, issue("saga-999", "999"))
	fake.refreshed = 0
	for range 10 {
		makeDue(t, st)
		drain(t, w)
	}
	if fake.refreshed != 5 {
		t.Errorf("asked %d times about an issue that doesn't exist", fake.refreshed)
	}
}

func TestRefreshWaitsForComicVine(t *testing.T) {
	st, fake, w := matchedSaga(t)
	fake.issues[49019] = append(fake.issues[49019], comicvine.Issue{ID: 6, Number: "6", Title: "Six"})
	land(t, st, issue("saga-006", "006"))

	w.Client = &slowVine{fakeVine: fake, left: peopleReserve - 1}
	drain(t, w)
	w.Client = fake
	if fake.refreshed != 0 {
		t.Error("used requests kept for people")
	}
	fake.refreshErr = comicvine.ErrDown
	if did, err := w.processOne(); did || !errors.Is(err, comicvine.ErrDown) {
		t.Errorf("did %v, %v", did, err)
	}
	fake.refreshErr = nil
	drain(t, w)
	if d := details(t, st)["saga-006"]; d.Title != "Six" {
		t.Errorf("after an outage: %+v", d)
	}

	// Trouble with this one volume doesn't hold up the others for good.
	land(t, st, issue("saga-008", "008"))
	fake.refreshErr = errors.New("comicvine: HTTP 404")
	if did, err := w.processOne(); !did || err == nil {
		t.Errorf("did %v, %v", did, err)
	}
	drain(t, w)
}

type duringRefresh struct {
	*fakeVine
	during func()
}

func (d *duringRefresh) RefreshVolumeIssues(id int) ([]comicvine.Issue, error) {
	d.during()
	return d.fakeVine.RefreshVolumeIssues(id)
}

func TestRefreshLeavesAMatchAPersonChangedMeanwhile(t *testing.T) {
	st, fake, w := matchedSaga(t)
	fake.issues[49019] = append(fake.issues[49019], comicvine.Issue{ID: 6, Number: "6", Title: "Six"})
	land(t, st, issue("saga-006", "006"))
	w.Client = &duringRefresh{fake, func() {
		if err := w.NoMatch("saga"); err != nil {
			t.Error(err)
		}
	}}
	drain(t, w)
	if d := details(t, st); len(d) != 0 {
		t.Errorf("filled in after No Match: %+v", d)
	}
	land(t, st, issue("saga-007", "007"))
	fake.refreshed = 0
	drain(t, w)
	if fake.refreshed != 0 {
		t.Error("looked up a series a person said has no match")
	}
}

// Annual 1 in the series' folder isn't issue 1, and has no details rather than
// the wrong ones.
func TestAnnualInAMatchedSeriesIsNotIssueOne(t *testing.T) {
	st, fake, w := matchedSaga(t)
	land(t, st, store.Issue{ID: "saga-a1", SeriesID: "saga", Filename: "Saga Annual 001 (2013).cbz", Number: "001", Position: 9})
	drain(t, w)
	if d, ok := details(t, st)["saga-a1"]; ok {
		t.Errorf("the annual got %+v", d)
	}
	if fake.refreshed != 1 {
		t.Errorf("asked %d times", fake.refreshed)
	}
}

// jobs is the comics that wait to be written, and takes them off.
func jobs(t *testing.T, st *store.Store) []string {
	t.Helper()
	var ids []string
	for {
		id, ok, err := st.NextWritebackJob()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			slices.Sort(ids)
			return ids
		}
		ids = append(ids, id)
		if err := st.MarkWritebackDone(id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAMatchWithAKeyGoesIntoTheFiles(t *testing.T) {
	st, fake, w := matchedSaga(t)
	if got := jobs(t, st); !slices.Equal(got, []string{"saga-001"}) {
		t.Fatalf("after the match: %v", got)
	}

	// Later only the comics that got something new.
	fake.issues[49019] = append(fake.issues[49019], comicvine.Issue{ID: 6, Number: "6", Title: "Six", CoverDate: "2012-08-15"})
	land(t, st, issue("saga-006", "006"), issue("saga-007", "007"))
	drain(t, w)
	if got := jobs(t, st); !slices.Equal(got, []string{"saga-006"}) {
		t.Fatalf("after two new comics: %v", got)
	}
}

func TestASeriesWithoutAMatchIsNotWritten(t *testing.T) {
	st, _, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 2)
	drain(t, w)
	if got := jobs(t, st); len(got) != 0 {
		t.Fatalf("waiting: %v", got)
	}
}

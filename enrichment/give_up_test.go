package enrichment

import (
	"errors"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
)

// Task 358: before, a series that failed five times counted as being looked up
// for good, and no one heard of it.
func TestAfterFiveFailuresASeriesWaitsInTheInbox(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	due := func() {
		t.Helper()
		if _, err := st.DB().Exec(`UPDATE enrichment_state SET last_attempt_at = 1`); err != nil {
			t.Fatal(err)
		}
	}
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()} // whose details aren't there
	fake.searchErr = errors.New("comicvine: API error 104: Filter Error")
	for n := 1; n <= 5; n++ {
		s, err := st.GetEnrichmentState("saga")
		if err != nil || s.Status != "queued" || s.Failure != "" {
			t.Fatalf("before try %d: %+v, %v", n, s, err)
		}
		due()
		if _, err := w.processOne(); err == nil {
			t.Fatal("no error")
		}
	}
	list, err := st.ListUnsureEnrichment()
	if err != nil || len(list) != 1 || list[0].Status != "unmatched" || list[0].Failure != fake.searchErr.Error() {
		t.Fatalf("in the Inbox: %+v, %v", list, err)
	}
	if n, _ := st.CountSeriesNotLookedUp(); n != 0 {
		t.Errorf("%d still being looked up", n)
	}

	// A restart tries again, and the series doesn't leave the Inbox for it.
	if err := st.ResetEnrichmentAttempts(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.processOne(); err == nil {
		t.Fatal("not tried again")
	}
	if s, _ := st.GetEnrichmentState("saga"); s.Status != "unmatched" || s.Failure == "" {
		t.Errorf("failed again: %+v", s)
	}
	if did, _ := w.processOne(); did {
		t.Error("tried once more at once")
	}
	fake.searchErr = nil
	fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
	if err := st.ResetEnrichmentAttempts(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	if s, _ := st.GetEnrichmentState("saga"); s.Status != "enriched" || s.Failure != "" {
		t.Errorf("answered at last: %+v", s)
	}
}

// What a person chose stays theirs when its details can't be had.
func TestAChosenVolumeThatFailsIsStillTheirs(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	if err := st.SetEnrichmentChosen("saga", 7); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if _, err := st.DB().Exec(`UPDATE enrichment_state SET last_attempt_at = 1`); err != nil {
			t.Fatal(err)
		}
		if _, err := w.processOne(); err == nil {
			t.Fatal("no error")
		}
	}
	s, _ := st.GetEnrichmentState("saga")
	if s.Status != "unmatched" || s.ChosenVolumeID != 7 || s.Failure == "" {
		t.Fatalf("%+v", s)
	}
	v := sagaVolume()
	v.ID = 7
	fake.volumes[7] = &comicvine.VolumeDetail{Volume: v}
	if err := st.ResetEnrichmentAttempts(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	if e, err := st.GetSeriesEnrichment("saga"); err != nil || e.VolumeID != 7 || e.Status != "confirmed" {
		t.Errorf("%+v, %v", e, err)
	}
}

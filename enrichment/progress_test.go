package enrichment

import (
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

func TestProgressCountsWhatIsLeft(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	seed(t, st, "monstress", "Monstress", 2015, 1)
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	p, err := w.Progress()
	if err != nil {
		t.Fatal(err)
	}
	if p != (Progress{Total: 2, Waiting: 1}) {
		t.Fatalf("while working: %+v", p)
	}

	// Paused: it goes on at the next look for work.
	next := time.Now().Add(pollEvery).UnixMilli()
	w.wakes.Store(next)
	if p, _ = w.Progress(); p.ContinuesAt != next {
		t.Fatalf("continues at %d, want %d", p.ContinuesAt, next)
	}

	// The one left failed three times, so it isn't due for about an hour.
	fake.searchErr = comicvine.ErrDown
	now := time.Now().UnixMilli()
	id := "saga"
	if s, _ := st.GetEnrichmentState(id); s.Status != "queued" {
		id = "monstress"
	}
	for range 3 {
		if err := st.RecordEnrichmentAttempt(id, now); err != nil {
			t.Fatal(err)
		}
	}
	p, _ = w.Progress()
	if at := time.UnixMilli(p.ContinuesAt).Sub(time.UnixMilli(now)); at < 64*time.Minute || at > 70*time.Minute {
		t.Fatalf("continues in %s, want 64 to 70 minutes", at)
	}

	// Given up on: nothing is waiting, so nothing continues.
	for range 2 {
		st.RecordEnrichmentAttempt(id, now)
	}
	if p, _ = w.Progress(); p != (Progress{Total: 2}) {
		t.Fatalf("given up: %+v", p)
	}
}

func TestProgressCountsSeriesNotQueuedYet(t *testing.T) {
	st, _, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	if err := st.SetEnrichmentStatus("saga", "enriched"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertSeries(store.Series{ID: "new", Name: "New", FolderPath: "/new"}); err != nil {
		t.Fatal(err)
	}
	if p, err := w.Progress(); err != nil || p != (Progress{Total: 2, Waiting: 1}) {
		t.Fatalf("%+v %v", p, err)
	}
}

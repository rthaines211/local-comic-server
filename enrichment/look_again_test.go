package enrichment

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

func sagas() []comicvine.Volume {
	return []comicvine.Volume{
		{ID: 1, Name: "Saga", StartYear: 2012, CountOfIssues: 72, Publisher: "Image", Description: "An epic space opera."},
		{ID: 2, Name: "Saga", StartYear: 2012, CountOfIssues: 12, Publisher: "Image", Description: "Series of trade paperbacks collecting Saga."},
	}
}

func setIssues(t *testing.T, st *store.Store, id string, n int) {
	t.Helper()
	var list []store.Issue
	for i := range n {
		list = append(list, store.Issue{ID: fmt.Sprintf("%s-%d", id, i), Filename: fmt.Sprintf("Saga %03d.cbz", i+1), Number: fmt.Sprint(i + 1), Position: i})
	}
	if err := st.ReplaceIssues(id, list); err != nil {
		t.Fatal(err)
	}
	s, err := st.GetSeries(id)
	if err != nil {
		t.Fatal(err)
	}
	s.IssueCount = n
	if err := st.UpsertSeries(*s); err != nil {
		t.Fatal(err)
	}
}

func drainAll(t *testing.T, w *Worker) {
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

// Seen with the real ComicVine: "Saga (2012)" with three issues went to the Inbox,
// because the books that collect it are a volume of the same name and year.
func TestSingleIssuesArentTheBooks(t *testing.T) {
	for pages, want := range map[int]string{32: "enriched", 160: "pending_review", 0: "pending_review"} {
		st, fake, w := newWorkerTest(t)
		fake.searchResults["Saga"] = sagas()
		fake.volumes[1] = &comicvine.VolumeDetail{Volume: sagas()[0]}
		w.Pages = func(*store.Series, store.Issue) int { return pages }
		if err := st.UpsertSeries(store.Series{ID: "saga", Name: "Saga (2012)", FolderPath: "/c/Saga (2012)"}); err != nil {
			t.Fatal(err)
		}
		setIssues(t, st, "saga", 3)
		drainAll(t, w)
		if s, _ := st.GetEnrichmentState("saga"); s.Status != want {
			t.Errorf("%d pages: %+v", pages, s)
		}
	}
	w := Wanted{Name: "Star Wars", Year: 2016, YearNamed: true, Issues: 3, Singles: true}
	if d := Match(w, []comicvine.Volume{
		{ID: 1, Name: "Star Wars", StartYear: 2015, CountOfIssues: 75},
		{ID: 2, Name: "Star Wars", StartYear: 2016, CountOfIssues: 30, Description: "Series of deluxe hardcovers collecting Star Wars."},
	}); d.Auto && d.Volume.ID == 1 {
		t.Errorf("another year than the folder's: %+v", d)
	}
}

// A series in the Inbox is looked up again when it has more comics, and only then.
func TestASeriesInTheInboxIsLookedUpAgain(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	fake.searchResults["Saga"] = sagas()
	fake.volumes[1] = &comicvine.VolumeDetail{Volume: sagas()[0]}
	if err := st.UpsertSeries(store.Series{ID: "saga", Name: "Saga (2012)", FolderPath: "/c/Saga (2012)"}); err != nil {
		t.Fatal(err)
	}
	setIssues(t, st, "saga", 3)
	drainAll(t, w)
	status := func() string { s, _ := st.GetEnrichmentState("saga"); return s.Status }
	if status() != "pending_review" {
		t.Fatal(status())
	}
	fake.searchErr = errors.New("asked again though nothing changed")
	drainAll(t, w)

	setIssues(t, st, "saga", 40)
	fake.searchErr = comicvine.ErrDown
	if did, err := w.processOne(); did || !errors.Is(err, comicvine.ErrDown) || status() != "pending_review" {
		t.Fatalf("no answer: %v %v %s", did, err, status())
	}
	fake.searchErr = nil
	drainAll(t, w)
	if status() != "enriched" {
		t.Errorf("with 40 issues: %s", status())
	}

	// Taken off by a person: theirs to decide, whatever is added.
	if err := w.Reset("saga"); err != nil {
		t.Fatal(err)
	}
	setIssues(t, st, "saga", 41)
	drainAll(t, w)
	if status() == "enriched" {
		t.Error("matched again what a person took off")
	}
}

// Task 336: ComicVine is asked with the other spelling only when the first found none.
func TestAndIsAskedForBothWays(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	v := comicvine.Volume{ID: 5, Name: "Batman and Robin", StartYear: 2011, CountOfIssues: 41}
	fake.searchResults["Batman and Robin"] = []comicvine.Volume{v}
	fake.searchResults["Batman & Robin"] = []comicvine.Volume{{ID: 6, Name: "Batman", StartYear: 2011, CountOfIssues: 53}}
	fake.volumes[5] = &comicvine.VolumeDetail{Volume: v}
	seed(t, st, "br", "Batman & Robin (2011)", 2011, 3)
	drainAll(t, w)
	if s, _ := st.GetEnrichmentState("br"); s.Status != "enriched" {
		t.Errorf("%+v", s)
	}
}

// Task 335: our own count stops the worker as ComicVine's would, and the time is
// when requests go again, not the next look.
func TestHeldBackByOurOwnCount(t *testing.T) {
	st, fake, _ := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	w := NewWorker(st, &usedUp{fake, map[comicvine.Kind]bool{comicvine.Searches: true}})
	for range 2 {
		if did, _ := w.processOne(); !did {
			break
		}
	}
	if !errors.Is(w.Problem(), comicvine.ErrLimit) {
		t.Fatal(w.Problem())
	}
	w.wakes.Store(time.Now().Add(pollEvery).UnixMilli())
	p, err := w.Progress()
	if in := time.Until(time.UnixMilli(p.ContinuesAt)); err != nil || in < 19*time.Minute || in > 26*time.Minute {
		t.Errorf("goes on in %s, %v", in, err)
	}
}

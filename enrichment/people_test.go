package enrichment

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/rthaines211/gutter-server/arcsync"
	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// batman is a series matched to a volume of n issues, with who made each unknown.
func batman(t *testing.T, st *store.Store, fake *fakeVine, n int) {
	t.Helper()
	if err := st.UpsertSeries(store.Series{ID: "bat", Name: "Batman", FolderPath: "/bat", IssueCount: n, Year: 2011}); err != nil {
		t.Fatal(err)
	}
	var issues []store.Issue
	for i := 1; i <= n; i++ {
		issues = append(issues, store.Issue{ID: fmt.Sprintf("bat-%d", i), SeriesID: "bat", Filename: fmt.Sprintf("Batman %03d.cbz", i), Number: fmt.Sprint(i), Position: i})
		fake.issues[7] = append(fake.issues[7], comicvine.Issue{ID: 100 + i, Number: fmt.Sprint(i), Title: fmt.Sprintf("Part %d", i), CoverDate: fmt.Sprintf("2012-%02d-01", i)})
	}
	if err := st.ReplaceIssues("bat", issues); err != nil {
		t.Fatal(err)
	}
	v := comicvine.Volume{ID: 7, Name: "Batman", StartYear: 2011, Publisher: "DC Comics", CountOfIssues: n}
	fake.searchResults["Batman"] = []comicvine.Volume{v}
	// ComicVine names the people of a volume without their jobs.
	fake.volumes[7] = &comicvine.VolumeDetail{Volume: v, Creators: []comicvine.Creator{{ID: 1, Name: "Scott Snyder"}, {ID: 2, Name: "Greg Capullo"}}}
}

func work(t *testing.T, w *Worker) {
	t.Helper()
	for range 50 {
		did, err := w.processOne()
		if err != nil {
			t.Fatal(err)
		}
		if !did {
			return
		}
	}
	t.Fatal("it never stops")
}

// Tasks 373 and 422, with a ComicVine key alone.
func TestPeopleAndStoriesOfEachIssue(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	batman(t, st, fake, 5)
	owls := comicvine.Named{ID: 900, Name: "Court of Owls"}
	fake.details = map[int]*comicvine.IssueDetail{}
	for i := 101; i <= 105; i++ {
		fake.details[i] = &comicvine.IssueDetail{ID: i, VolumeID: 7, Creators: []comicvine.Creator{{ID: 1, Name: "Scott Snyder", Role: "writer"}}}
	}
	for _, i := range []int{104, 102, 103} {
		fake.details[i].Arcs = []comicvine.Named{owls}
	}
	fake.details[105].Creators = append(fake.details[105].Creators, comicvine.Creator{ID: 3, Name: "Jim Lee", Role: "cover"})
	fake.details[103].Creators = append(fake.details[103].Creators, comicvine.Creator{ID: 2, Name: "Greg Capullo", Role: "penciler, cover"})
	told := 0
	w.Stories = func() { told++ }
	work(t, w)

	if slices.Sort(fake.detailsAsked); !slices.Equal(fake.detailsAsked, []int{101, 102, 103, 104, 105}) {
		t.Fatalf("asked about %v", fake.detailsAsked)
	}
	if told == 0 {
		t.Error("nobody heard of the stories")
	}
	e, err := st.GetIssueEnrichment("bat-5")
	if err != nil {
		t.Fatal(err)
	}
	var who []store.Creator
	if err := json.Unmarshal([]byte(e.Creators), &who); err != nil || len(who) != 2 || who[1].Role != "cover" {
		t.Errorf("issue 5 is by %q", e.Creators)
	}
	// The series gets the jobs that ComicVine's volume lacks.
	se, _ := st.GetSeriesEnrichment("bat")
	want := `[{"id":1,"name":"Scott Snyder","role":"writer"},{"id":2,"name":"Greg Capullo","role":"penciler, cover"},{"id":3,"name":"Jim Lee","role":"cover"}]`
	if se.Creators != want {
		t.Errorf("the series is by %s", se.Creators)
	}

	// Asked once: also after a restart, a new list and a match that is taken off.
	if _, _, err := w.saveIssues("bat", "Batman", fake.issues[7], false); err != nil {
		t.Fatal(err)
	}
	if err := w.NoMatch("bat"); err != nil {
		t.Fatal(err)
	}
	if err := w.Pick("bat", 7); err != nil {
		t.Fatal(err)
	}
	work(t, NewWorker(st, fake))
	if len(fake.detailsAsked) != 5 {
		t.Errorf("asked %d times", len(fake.detailsAsked))
	}
	if again, _ := st.GetIssueEnrichment("bat-5"); again == nil || again.Creators != e.Creators {
		t.Errorf("after another match: %+v", again)
	}

	// The arc has its three issues in order.
	if err := arcsync.NewCVRebuilder(st, nil).RunOnce(); err != nil {
		t.Fatal(err)
	}
	arcs, err := st.ListArcsUpdatedSince(0)
	if err != nil || len(arcs) != 1 || arcs[0].Name != "Court of Owls" || arcs[0].Publisher != "DC Comics" {
		t.Fatalf("arcs: %+v, %v", arcs, err)
	}
	ids, _ := st.ListIssueIDsForArcs([]string{arcs[0].ID})
	if got := ids[arcs[0].ID]; !slices.Equal(got, []string{"bat-2", "bat-3", "bat-4"}) {
		t.Errorf("Court of Owls is %v", got)
	}
}

// What people open is asked for right away, and only once. With ComicVine down the
// question isn't used up.
func TestPeopleOfAnIssueSomeoneOpens(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	batman(t, st, fake, 1)
	work(t, w) // no questions about single issues left
	fake.details = map[int]*comicvine.IssueDetail{101: {ID: 101, Creators: []comicvine.Creator{{ID: 1, Name: "Scott Snyder", Role: "writer"}}}}
	fake.detailErr = comicvine.ErrDown
	if _, err := w.People(101); !comicvine.Outage(err) {
		t.Errorf("down: %v", err)
	}
	fake.detailErr = nil
	for range 2 {
		if who, err := w.People(101); err != nil || len(who) != 1 || who[0].Name != "Scott Snyder" {
			t.Errorf("%v, %v", who, err)
		}
	}
	if len(fake.detailsAsked) != 1 {
		t.Errorf("asked %d times", len(fake.detailsAsked))
	}
}

// With a matching data file, which says it all, nothing is asked in the background.
func TestADataFileSavesTheQuestions(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	batman(t, st, fake, 3)
	fake.details = map[int]*comicvine.IssueDetail{}
	w.FromFile = func() bool { return true }
	work(t, w)
	if len(fake.detailsAsked) != 0 {
		t.Errorf("asked about %v", fake.detailsAsked)
	}
}

// Task 401.
func TestWhatSomeoneReadsIsLookedUpFirst(t *testing.T) {
	st, _, _ := newWorkerTest(t)
	for _, s := range []struct {
		id, added string
	}{{"aardvark", "2020-01-01"}, {"batman", "2020-01-01"}, {"saga", "2020-01-01"}, {"zatanna", "2026-12-01"}} {
		seed(t, st, s.id, s.id, 0, 1)
		if _, err := st.DB().Exec(`UPDATE series SET created_at = ? WHERE id = ?`, s.added+" 00:00:00", s.id); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{"batman", "saga"} {
		at := int64(1_700_000_000_000 + i*1000)
		if err := st.UpsertProgress(store.Progress{ComicID: id + "-001", CurrentPage: 3, TotalPages: 20, ReadAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for range 4 {
		s, err := st.NextQueuedEnrichment(1_800_000_000_000, false)
		if err != nil || s == nil {
			t.Fatal(s, err)
		}
		got = append(got, s.SeriesID)
		if err := st.SetEnrichmentStatus(s.SeriesID, "unmatched"); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"saga", "batman", "zatanna", "aardvark"}; !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

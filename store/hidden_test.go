package store

import (
	"slices"
	"testing"
	"time"
)

func hiddenLibrary(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	for _, id := range []string{"saga", "saga-annual", "manuals", "batman"} {
		if err := s.UpsertSeries(Series{ID: id, Name: id, FolderPath: "/c/" + id, IssueCount: 2}); err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceIssues(id, []Issue{{ID: id + "-1", SeriesID: id, Filename: id + " 001.cbz", Number: "1"}, {ID: id + "-2", SeriesID: id, Filename: id + " 002.cbz", Number: "2", Position: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetAnnualParent("saga-annual", "saga"); err != nil {
		t.Fatal(err)
	}
	return s
}

func shownIDs(t *testing.T, s *Store) []string {
	t.Helper()
	list, err := s.ListShownSeries()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, sr := range list {
		ids = append(ids, sr.ID)
	}
	slices.Sort(ids)
	listed, err := s.ListShownSeriesIDs()
	slices.Sort(listed)
	if err != nil || !slices.Equal(ids, listed) {
		t.Fatalf("series %v, ids %v, %v", ids, listed, err)
	}
	return ids
}

func TestHiddenSeriesAndItsAnnualsAreGone(t *testing.T) {
	s := hiddenLibrary(t)
	places := []Progress{{ComicID: "saga-1", CurrentPage: 3, TotalPages: 20}, {ComicID: "saga-annual-1", CurrentPage: 4, TotalPages: 20}, {ComicID: "batman-1", CurrentPage: 5, TotalPages: 20}}
	if err := s.BatchUpsertProgress(places); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSeriesHidden([]string{"saga"}, true); err != nil {
		t.Fatal(err)
	}
	if got := shownIDs(t, s); !slices.Equal(got, []string{"batman", "manuals"}) {
		t.Errorf("shown: %v", got)
	}
	if got, _ := s.ListProgressComicIDs(); !slices.Equal(got, []string{"batman-1"}) {
		t.Errorf("places: %v", got)
	}
	if got, _ := s.ListInProgress(); len(got) != 1 {
		t.Errorf("continue reading: %v", got)
	}
	if got, _ := s.SearchIssues("saga", 10); len(got) != 0 {
		t.Errorf("search: %v", got)
	}
	if got, _ := s.ListIssueIDs(); len(got) != 4 {
		t.Errorf("issues: %v", got)
	}
	if got, err := s.ListHiddenSeries(); err != nil || len(got) != 1 || got[0].ID != "saga" || got[0].IssueCount != 4 {
		t.Errorf("hidden: %+v %v", got, err)
	}
	if got, _ := s.ListSeries(); len(got) != 4 {
		t.Errorf("a scan has to know all of them: %d", len(got))
	}

	// Shown again, a device that was in step gets all of it back, also the places
	// it had from long ago.
	if _, err := s.db.Exec(`UPDATE reading_progress SET updated_at = '2001-02-03 04:05:06'; UPDATE series SET updated_at = '2001-02-03 04:05:06'`); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Unix() - 5
	if err := s.SetSeriesHidden([]string{"saga"}, false); err != nil {
		t.Fatal(err)
	}
	if got := shownIDs(t, s); len(got) != 3 {
		t.Errorf("shown again: %v", got)
	}
	changed, _ := s.ListShownSeriesUpdatedSince(since)
	back, _ := s.ListProgressUpdatedSince(since)
	if len(changed) != 1 || changed[0].ID != "saga" || len(back) != 2 {
		t.Errorf("a device gets %v and places %v", changed, back)
	}
	if back[0].UpdatedAt.Year() != 2001 {
		t.Errorf("read on %v, which it wasn't", back[0].UpdatedAt)
	}
}

func TestHidingRefusesWhatCannotBeUndone(t *testing.T) {
	s := hiddenLibrary(t)
	if err := s.SetSeriesHidden([]string{"batman", "nobody"}, true); err != ErrNotFound {
		t.Errorf("unknown series: %v", err)
	}
	if err := s.SetSeriesHidden([]string{"saga-annual"}, true); err != ErrShownInside {
		t.Errorf("annuals in a series: %v", err)
	}
	if got := shownIDs(t, s); len(got) != 3 {
		t.Errorf("half of it was done: %v", got)
	}
	if err := s.SetSeriesHidden([]string{"manuals"}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAnnualParent("manuals", "batman"); err != ErrBadAnnualParent {
		t.Errorf("a hidden series in another: %v", err)
	}
}

func TestListsKeepTheirHiddenSeries(t *testing.T) {
	s := hiddenLibrary(t)
	id, err := s.CreateCollection("Mine", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, sr := range []string{"saga", "manuals", "batman"} {
		if err := s.AddSeriesToCollection(int(id), sr); err != nil {
			t.Fatal(err)
		}
	}
	q := Queue{ID: "q", Name: "Next"}
	if err := s.UpsertQueue(q, []string{"saga", "manuals", "batman"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSeriesHidden([]string{"manuals"}, true); err != nil {
		t.Fatal(err)
	}
	// A device turns both around, not knowing of the hidden one.
	if err := s.ReorderCollectionSeries(int(id), []string{"batman", "saga"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertQueue(q, []string{"batman", "saga"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"batman", "saga", "manuals"}
	if got, _ := s.ListCollectionSeriesIDs(int(id)); !slices.Equal(got, want) {
		t.Errorf("collection: %v", got)
	}
	if got, _ := s.ListQueueSeriesIDs("q"); !slices.Equal(got, want) {
		t.Errorf("queue: %v", got)
	}
	// What was taken out on purpose stays out.
	if err := s.UpsertQueue(q, []string{"saga"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListQueueSeriesIDs("q"); !slices.Equal(got, []string{"saga", "manuals"}) {
		t.Errorf("queue: %v", got)
	}
}

// A rescan, another name on disk and being gone for a while don't bring it back.
func TestHiddenStaysHidden(t *testing.T) {
	s := hiddenLibrary(t)
	if err := s.SetSeriesHidden([]string{"manuals"}, true); err != nil {
		t.Fatal(err)
	}
	still := func(id, after string) {
		t.Helper()
		if got, err := s.HiddenSeriesIDs(); err != nil || !got[id] {
			t.Errorf("after %s: %v %v", after, got, err)
		}
	}
	if err := s.UpsertSeries(Series{ID: "manuals", Name: "manuals", FolderPath: "/c/manuals", IssueCount: 3}); err != nil {
		t.Fatal(err)
	}
	still("manuals", "a scan")
	if err := s.JoinSeries("manuals", "books", "/c/books", "Books", true); err != nil {
		t.Fatal(err)
	}
	still("books", "joining")
	if err := s.SplitSeries("books", []SeriesPart{{Series: Series{ID: "guides", Name: "Guides", FolderPath: "/c/guides"}, Comics: []string{"manuals-1"}}}); err != nil {
		t.Fatal(err)
	}
	still("guides", "splitting")
}

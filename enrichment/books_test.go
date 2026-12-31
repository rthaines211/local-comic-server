package enrichment_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/store"
)

// lookedUp scans root and waits until every series was looked up.
func lookedUp(t *testing.T, site *testvine.Site, root string) (*store.Store, *enrichment.Worker) {
	t.Helper()
	st, err := store.NewStore(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := enrichment.NewWorker(st, site.Client(t))
	scanned(t, st, root)
	w.Start()
	t.Cleanup(w.Stop)
	settled(t, st)
	return st, w
}

func scanned(t *testing.T, st *store.Store, root string) {
	t.Helper()
	if err := server.ScanLibrary([]string{root}, st, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
}

func settled(t *testing.T, st *store.Store) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		n, err := st.CountSeriesNotLookedUp()
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d series still to look up", n)
		}
	}
}

func inFolder(t *testing.T, st *store.Store, folder string) (*store.Series, map[string]store.IssueEnrichment) {
	t.Helper()
	all, err := st.ListSeries()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if filepath.Base(s.FolderPath) != folder {
			continue
		}
		have, err := st.ListIssueEnrichmentForSeries(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		issues, _ := st.ListIssues(s.ID)
		out := map[string]store.IssueEnrichment{}
		for _, i := range issues {
			out[i.Filename] = have[i.ID]
		}
		return &s, out
	}
	t.Fatalf("no series in %s", folder)
	return nil, nil
}

func volumeOf(st *store.Store, id string) int {
	e, err := st.GetSeriesEnrichment(id)
	if err != nil {
		return 0
	}
	return e.VolumeID
}

func aBook(site *testvine.Site, name string, year int, publisher, date string) int {
	id := site.Add(name, year, 1, publisher)
	if site.Issues == nil {
		site.Issues = map[int][]comicvine.Issue{}
	}
	site.Issues[id] = []comicvine.Issue{{ID: id * 1000, Number: "1", CoverDate: date}}
	return id
}

// Task 375: a folder of graphic novels.
func TestAFolderOfSeparateBooks(t *testing.T) {
	site := &testvine.Site{}
	watchmen := site.Add("Watchmen", 1986, 12, "DC Comics")
	site.AddIssues(watchmen, 12)
	book := aBook(site, "Watchmen", 1987, "DC Comics", "1987-12-01")
	aBook(site, "Watchmen", 2014, "DC Comics", "2014-05-01")
	aBook(site, "Watchmen", 1998, "Panini Comics", "1998-01-01")
	joke := aBook(site, "Batman: The Killing Joke", 1988, "DC Comics", "1988-07-01")
	maus := aBook(site, "Maus", 1991, "Pantheon", "1991-09-01")
	for i := range 9 {
		aBook(site, "Superman", 1980+i, "DC Comics", fmt.Sprintf("%d-01-01", 1980+i))
	}
	root := t.TempDir()
	for _, f := range []string{"Watchmen.cbz", "The Killing Joke.cbz", "Maus (1991).cbz", "Superman.cbz", "My Own Drawings.cbz"} {
		comic(t, "", root, "Graphic Novels", f)
	}
	st, w := lookedUp(t, site, root)
	s, got := inFolder(t, st, "Graphic Novels")
	for file, want := range map[string]struct {
		id          int
		title, date string
	}{
		"Watchmen.cbz":         {book * 1000, "Watchmen", "1987-12-01"},
		"The Killing Joke.cbz": {joke * 1000, "Batman: The Killing Joke", "1988-07-01"},
		"Maus (1991).cbz":      {maus * 1000, "Maus", "1991-09-01"},
		"Superman.cbz":         {}, // there are nine
		"My Own Drawings.cbz":  {},
	} {
		if g := got[file]; g.VineID != want.id || g.Title != want.title || g.CoverDate != want.date {
			t.Errorf("%s: %d %q %s", file, g.VineID, g.Title, g.CoverDate)
		}
	}
	if s.Name != "Graphic Novels" || volumeOf(st, s.ID) != 0 {
		t.Errorf("the series is %s with volume %d", s.Name, volumeOf(st, s.ID))
	}
	if q, _ := st.ListUnsureEnrichment(); len(q) != 0 {
		t.Errorf("in the Inbox: %+v", q)
	}

	// Another book for the folder.
	blankets := aBook(site, "Blankets", 2003, "Top Shelf", "2003-07-01")
	comic(t, "", root, "Graphic Novels", "Blankets.cbz")
	scanned(t, st, root)
	w.Kick()
	for range 200 {
		if _, got = inFolder(t, st, "Graphic Novels"); got["Blankets.cbz"].VineID != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got["Blankets.cbz"].VineID != blankets*1000 || got["Watchmen.cbz"].VineID != book*1000 {
		t.Errorf("after a new book: %+v", got)
	}
}

// Task 376: the books of one series.
func TestTheBooksOfASeries(t *testing.T) {
	site := &testvine.Site{}
	monthly := func(name string, year, n int) int {
		id := site.Add(name, year, n, "Image")
		site.AddIssues(id, n)
		for i := range site.Issues[id] {
			site.Issues[id][i].CoverDate = time.Date(year, time.Month(i+1), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		}
		return id
	}
	books := func(name string, year, n int) int {
		id := site.Add(name, year, n, "Image")
		site.Vols[id-1].Description = "Trade paperback collections of the series."
		site.AddIssues(id, n)
		for i := range site.Issues[id] {
			site.Issues[id][i].Title = fmt.Sprintf("Book %d", i+1)
			site.Issues[id][i].CoverDate = time.Date(year, time.Month(6*i+1), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		}
		return id
	}
	girls := monthly("Paper Girls", 2015, 30)
	girlsBooks := books("Paper Girls", 2016, 6)
	low := monthly("Low", 2014, 26)
	monthly("Daredevil", 1998, 119)
	monthly("Daredevil", 2011, 36)
	monthly("Daredevil", 2014, 18)
	books("Daredevil", 2012, 7)
	twice := monthly("Twice", 2012, 30)
	books("Twice", 2012, 5)
	books("Twice", 2013, 5)

	root := t.TempDir()
	for i := 1; i <= 6; i++ {
		comic(t, "", root, "Paper Girls", fmt.Sprintf("Paper Girls Vol. %d.cbz", i))
	}
	for i := 1; i <= 2; i++ {
		comic(t, "", root, "Low", fmt.Sprintf("Low Vol. %d.cbz", i))
		comic(t, "", root, "Daredevil", fmt.Sprintf("Daredevil Vol. %d.cbz", i))
		comic(t, "", root, "Daredevil (2014)", fmt.Sprintf("Daredevil v0%d.cbz", i))
		comic(t, "", root, "Twice", fmt.Sprintf("Twice Vol. %d.cbz", i))
	}
	st, w := lookedUp(t, site, root)
	s, got := inFolder(t, st, "Paper Girls")
	if v := volumeOf(st, s.ID); v != girlsBooks {
		t.Errorf("Paper Girls is matched to %d", v)
	}
	if g := got["Paper Girls Vol. 2.cbz"]; g.Title != "Book 2" || g.CoverDate != "2016-07-01" {
		t.Errorf("volume 2: %+v", g)
	}
	for _, folder := range []string{"Low", "Daredevil", "Daredevil (2014)", "Twice"} {
		if s, _ := inFolder(t, st, folder); volumeOf(st, s.ID) != 0 {
			t.Errorf("%s is matched to %d without asking", folder, volumeOf(st, s.ID))
		}
	}
	// A person who picks the single issues gets that series' details, and no titles.
	for folder, v := range map[string]int{"Low": low, "Twice": twice, "Paper Girls": girls} {
		s, _ := inFolder(t, st, folder)
		if err := w.Pick(s.ID, v); err != nil {
			t.Fatal(folder, err)
		}
		_, got := inFolder(t, st, folder)
		for file, g := range got {
			if g.VineID != 0 || g.Title != "" {
				t.Errorf("%s has the title of a single issue: %+v", file, g)
			}
		}
		if volumeOf(st, s.ID) != v {
			t.Errorf("%s: the pick didn't take", folder)
		}
	}
}

// Volumes of several series in one folder.
func TestAFolderOfCollectedSeries(t *testing.T) {
	site := &testvine.Site{}
	saga := site.Add("Saga", 2012, 10, "Image")
	site.Vols[saga-1].Description = "Trade paperbacks collecting Saga."
	site.AddIssues(saga, 10)
	site.AddIssues(site.Add("Saga", 2012, 72, "Image"), 72)
	aBook(site, "Maus", 1991, "Pantheon", "1991-09-01")
	root := t.TempDir()
	for _, f := range []string{"Saga Vol. 1.cbz", "Saga Vol. 2.cbz", "Maus.cbz"} {
		comic(t, "", root, "TPBs", f)
	}
	st, _ := lookedUp(t, site, root)
	_, got := inFolder(t, st, "TPBs")
	if got["Saga Vol. 2.cbz"].VineID != saga*1000+2 || got["Maus.cbz"].Title != "Maus" {
		t.Errorf("%+v", got)
	}
}

// Task 377: two Daredevils in one folder.
func TestTwoRunsInOneFolder(t *testing.T) {
	site := &testvine.Site{}
	run := func(year, n int) int {
		id := site.Add("Daredevil", year, n, "Marvel")
		site.AddIssues(id, n)
		for i := range site.Issues[id] {
			site.Issues[id][i].CoverDate = fmt.Sprintf("%d-%02d-01", year, i+1)
		}
		return id
	}
	first, second := run(1998, 12), run(2011, 12)
	lone := site.Add("Lone", 2011, 12, "Marvel")
	site.AddIssues(lone, 12)
	root := t.TempDir()
	for i := 1; i <= 2; i++ {
		comic(t, "", root, "Daredevil", fmt.Sprintf("Daredevil %03d (1998).cbz", i))
		comic(t, "", root, "Daredevil", fmt.Sprintf("Daredevil %03d (2011).cbz", i))
		comic(t, "", root, "Lone (2011)", fmt.Sprintf("Lone %03d (2011).cbz", i))
	}
	comic(t, "", root, "Lone (2011)", "Lone 001 (2012) (digital).cbz") // a second copy
	comic(t, "<Year>2020</Year><Month>1</Month>", root, "Lone (2011)", "Lone 003.cbz")
	st, w := lookedUp(t, site, root)
	if s, _ := inFolder(t, st, "Lone (2011)"); volumeOf(st, s.ID) != lone {
		t.Error("a second copy isn't another series")
	}
	s, _ := inFolder(t, st, "Daredevil")
	state, err := st.GetEnrichmentState(s.ID)
	if err != nil || state.Status != "pending_review" || !strings.Contains(state.Candidates, "2011") {
		t.Fatalf("%+v %v", state, err)
	}
	why, err := enrichment.MixedReason(st, s)
	if err != nil || !strings.Contains(why, "two number 1s") || !strings.Contains(why, "1998 and 2011") {
		t.Errorf("%q %v", why, err)
	}
	if err := w.Pick(s.ID, second); err != nil {
		t.Fatal(err)
	}
	_, got := inFolder(t, st, "Daredevil")
	if got["Daredevil 001 (1998).cbz"].VineID != 0 || got["Daredevil 001 (2011).cbz"].VineID != second*1000+1 {
		t.Errorf("picked the second: %+v", got)
	}

	// What an older version did.
	issues, _ := st.ListIssues(s.ID)
	for _, i := range issues {
		if i.Number == "1" {
			if err := st.UpsertIssueEnrichment(store.IssueEnrichment{IssueID: i.ID, VineID: first*1000 + 1, Title: "Part 1", CoverDate: "1998-01-01"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	w.Stop()
	w = enrichment.NewWorker(st, site.Client(t))
	w.Start()
	defer w.Stop()
	_, got = inFolder(t, st, "Daredevil")
	if got["Daredevil 001 (1998).cbz"].VineID != first*1000+1 || got["Daredevil 001 (2011).cbz"].VineID != 0 {
		t.Errorf("mended: %+v", got)
	}
}

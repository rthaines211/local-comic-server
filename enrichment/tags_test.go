package enrichment

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// say stores what the comics' own details say of ComicVine's numbers.
func say(t *testing.T, st *store.Store, series string, tags map[string]store.VineTag) {
	t.Helper()
	d := map[string]store.FileDetails{}
	for id, tag := range tags {
		d[id] = store.FileDetails{VineIssue: tag.Issue, VineVolume: tag.Volume}
	}
	if err := st.SaveFileDetails(series, "", d); err != nil {
		t.Fatal(err)
	}
}

// oddFolder is a folder "stuff to read" with n comics, which are Saga's.
func oddFolder(t *testing.T, n int) (*store.Store, *fakeVine, *Worker) {
	t.Helper()
	st, fake, w := newWorkerTest(t)
	seed(t, st, "odd", "stuff to read", 0, n)
	var issues []store.Issue
	for i := 1; i <= n; i++ {
		issues = append(issues, store.Issue{ID: fmt.Sprintf("odd-%d", i), SeriesID: "odd",
			Filename: fmt.Sprintf("stuff to read %03d.cbz", i), Number: fmt.Sprintf("%03d", i), Position: i})
	}
	if err := st.ReplaceIssues("odd", issues); err != nil {
		t.Fatal(err)
	}
	fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
	fake.volumes[7] = &comicvine.VolumeDetail{Volume: vol(7, "Other", 1999, 3)}
	fake.volumeOf = map[int]int{}
	for i := 1; i <= 9; i++ {
		fake.issues[49019] = append(fake.issues[49019], comicvine.Issue{ID: 1000 + i, Number: fmt.Sprint(i), Title: fmt.Sprintf("Chapter %d", i)})
		fake.issues[7] = append(fake.issues[7], comicvine.Issue{ID: 700 + i, Number: fmt.Sprint(i)})
		fake.volumeOf[1000+i], fake.volumeOf[700+i] = 49019, 7
	}
	return st, fake, w
}

func state(t *testing.T, st *store.Store, id string) *store.EnrichmentState {
	t.Helper()
	s, err := st.GetEnrichmentState(id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func firstChoice(t *testing.T, s *store.EnrichmentState) int {
	t.Helper()
	var c []Candidate
	if err := json.Unmarshal([]byte(s.Candidates), &c); err != nil || len(c) == 0 {
		t.Fatalf("no choices: %+v, %v", s, err)
	}
	return c[0].VolumeID
}

func TestTheNumberInTheComicsSaysWhatTheSeriesIs(t *testing.T) {
	st, fake, w := oddFolder(t, 3)
	fake.searchErr = errors.New("nobody needs to search")
	say(t, st, "odd", map[string]store.VineTag{"odd-1": {Issue: 1001}, "odd-3": {Issue: 1003}})
	drain(t, w)
	e, err := st.GetSeriesEnrichment("odd")
	if err != nil || e.VolumeID != 49019 || e.Status != "auto" {
		t.Fatalf("matched to %+v, %v", e, err)
	}
	im, _ := st.ListIssueEnrichmentForSeries("odd")
	if im["odd-1"].Title != "Chapter 1" || im["odd-2"].Title != "Chapter 2" || im["odd-3"].Title != "Chapter 3" {
		t.Errorf("titles %+v", im)
	}
	if fake.lookups != 1 {
		t.Errorf("%d issues looked up, one says it all", fake.lookups)
	}
}

func TestANumberOfTheVolumeWillDo(t *testing.T) {
	st, fake, w := oddFolder(t, 1)
	say(t, st, "odd", map[string]store.VineTag{"odd-1": {Volume: 49019}})
	drain(t, w)
	if e, err := st.GetSeriesEnrichment("odd"); err != nil || e.VolumeID != 49019 || fake.lookups != 0 {
		t.Fatalf("%+v, %v, %d lookups", e, err, fake.lookups)
	}
}

// Numbers that don't settle it are offered in the Inbox, first.
func TestNumbersThatDontSettleItAreAsked(t *testing.T) {
	typedYear := 1987
	for name, c := range map[string]struct {
		tags  map[string]store.VineTag
		typed *int
		want  int // the first choice, 0 for none
	}{
		"two series in one folder": {tags: map[string]store.VineTag{"odd-1": {Issue: 1001}, "odd-2": {Issue: 1002}, "odd-3": {Issue: 703}}, want: 49019},
		"one comic of three":       {tags: map[string]store.VineTag{"odd-2": {Issue: 1002}}, want: 49019},
		"another year was typed":   {tags: map[string]store.VineTag{"odd-1": {Issue: 1001}, "odd-2": {Issue: 1002}}, typed: &typedYear, want: 49019},
		"ComicVine dropped them":   {tags: map[string]store.VineTag{"odd-1": {Issue: 5}, "odd-2": {Issue: 6}}},
		"a volume it dropped":      {tags: map[string]store.VineTag{"odd-1": {Volume: 5}, "odd-2": {Volume: 5}}},
	} {
		t.Run(name, func(t *testing.T) {
			st, _, w := oddFolder(t, 3)
			say(t, st, "odd", c.tags)
			if c.typed != nil {
				if err := st.UpdateSeriesMetadata("odd", store.SeriesMetadataPatch{Year: c.typed}); err != nil {
					t.Fatal(err)
				}
			}
			drain(t, w)
			s := state(t, st, "odd")
			if c.want == 0 {
				if s.Status != "unmatched" {
					t.Fatalf("%+v", s)
				}
				return
			}
			if s.Status != "pending_review" || firstChoice(t, s) != c.want {
				t.Fatalf("%+v", s)
			}
		})
	}
}

// A name that would match by itself doesn't when the comics say another volume.
func TestNumbersStopAMatchByName(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	if err := st.ReplaceIssues("saga", []store.Issue{issue("saga-1", "1"), issue("saga-2", "2"), issue("saga-3", "3")}); err != nil {
		t.Fatal(err)
	}
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
	fake.volumes[7] = &comicvine.VolumeDetail{Volume: vol(7, "Other", 1999, 3)}
	fake.volumeOf = map[int]int{701: 7}
	fake.issues[7] = []comicvine.Issue{{ID: 701, Number: "1"}}
	say(t, st, "saga", map[string]store.VineTag{"saga-1": {Issue: 701}})
	drain(t, w)
	if s := state(t, st, "saga"); s.Status != "pending_review" || firstChoice(t, s) != 7 {
		t.Fatalf("%+v", s)
	}
}

// Comics are read in the background after a scan. What was asked before that is
// answered once their number is known, but not what a person decided.
func TestANumberReadLaterAnswersTheInbox(t *testing.T) {
	st, _, w := oddFolder(t, 1)
	drain(t, w)
	if s := state(t, st, "odd"); s.Status != "unmatched" {
		t.Fatalf("%+v", s)
	}
	say(t, st, "odd", map[string]store.VineTag{"odd-1": {Issue: 1001}})
	drain(t, w)
	if s := state(t, st, "odd"); s.Status != "enriched" {
		t.Fatalf("%+v", s)
	}
	if err := w.Reset("odd"); err != nil {
		t.Fatal(err)
	}
	say(t, st, "odd", map[string]store.VineTag{"odd-1": {Issue: 1002}})
	drain(t, w)
	if s := state(t, st, "odd"); s.Status != "unmatched" {
		t.Fatalf("a person took the match off, and LCS put one on: %+v", s)
	}
}

// duringSearch has the comic read while ComicVine is asked for the folder's name.
type duringSearch struct {
	*fakeVine
	do func()
}

func (d *duringSearch) SearchVolumes(n string) ([]comicvine.Volume, error) {
	d.do()
	return d.fakeVine.SearchVolumes(n)
}

func TestANumberReadDuringTheSearchCounts(t *testing.T) {
	st, fake, _ := oddFolder(t, 1)
	w := NewWorker(st, &duringSearch{fake, func() { say(t, st, "odd", map[string]store.VineTag{"odd-1": {Issue: 1001}}) }})
	drain(t, w)
	if s := state(t, st, "odd"); s.Status != "enriched" {
		t.Fatalf("%+v", s)
	}
}

// A folder "New" is what its comics say, also when they are read while ComicVine
// is asked for "New", and even when it has a series of that name.
func TestANameReadDuringTheSearchCounts(t *testing.T) {
	for name, found := range map[string][]comicvine.Volume{"nothing": nil, "a series called New": {vol(7, "New", 1999, 3)}} {
		t.Run(name, func(t *testing.T) {
			st, fake, w := newWorkerTest(t)
			if err := st.UpsertSeries(store.Series{ID: "new", Name: "New", FolderPath: "/c/New", IssueCount: 3}); err != nil {
				t.Fatal(err)
			}
			if err := st.ReplaceIssues("new", []store.Issue{issue("new-1", "1"), issue("new-2", "2"), issue("new-3", "3")}); err != nil {
				t.Fatal(err)
			}
			fake.searchResults["New"] = found
			fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
			fake.volumes[7] = &comicvine.VolumeDetail{Volume: vol(7, "New", 1999, 3)}
			fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
			w.Client = &duringSearch{fake, func() {
				d := map[string]store.FileDetails{}
				for _, id := range []string{"new-1", "new-2", "new-3"} {
					d[id] = store.FileDetails{Series: "Saga"}
				}
				if err := st.SaveFileDetails("new", "", d); err != nil {
					t.Error(err)
				}
			}}
			drain(t, w)
			if e, err := st.GetSeriesEnrichment("new"); err != nil || e.VolumeID != 49019 {
				t.Fatalf("matched to %+v, %v; %+v", e, err, state(t, st, "new"))
			}
		})
	}
}

func TestTheWorkerWaitsForFilesBeingRead(t *testing.T) {
	st, _, w := oddFolder(t, 1)
	reading := true
	w.Reading = func() bool { return reading }
	drain(t, w)
	if s := state(t, st, "odd"); s.Status != "queued" || s.Attempts != 0 {
		t.Fatalf("asked before its comic was read: %+v", s)
	}
	// A scan saves a series before its comics.
	if err := st.UpsertSeries(store.Series{ID: "new", Name: "New", FolderPath: "/new"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnqueueMissingEnrichment(); err != nil {
		t.Fatal(err)
	}
	drain(t, w)
	if s := state(t, st, "new"); s.Status != "queued" || s.Attempts != 0 {
		t.Fatalf("asked before its comics were saved: %+v", s)
	}
	reading = false // the file couldn't be read
	drain(t, w)
	if s := state(t, st, "odd"); s.Status != "unmatched" {
		t.Fatalf("%+v", s)
	}
}

// usedUp has none left of some kinds.
type usedUp struct {
	*fakeVine
	kinds map[comicvine.Kind]bool
}

func (u *usedUp) Available(k comicvine.Kind) int {
	if u.kinds[k] {
		return 0
	}
	return 999
}

// Task 331: with the issue lists used up, the other series are still searched for.
func TestSearchesDontWaitForLists(t *testing.T) {
	st, fake, _ := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	seed(t, st, "none", "Unknown", 2012, 1)
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
	u := &usedUp{fake, map[comicvine.Kind]bool{comicvine.Lists: true}}
	w := NewWorker(st, u)
	drain(t, w)
	if s := state(t, st, "none"); s.Status != "unmatched" {
		t.Errorf("not searched for: %+v", s)
	}
	if s := state(t, st, "saga"); s.Status != "queued" {
		t.Fatalf("%+v", s)
	}
	u.kinds = nil
	if _, err := st.DB().Exec(`UPDATE enrichment_state SET last_attempt_at = 1 WHERE status = 'queued'`); err != nil {
		t.Fatal(err)
	}
	drain(t, w)
	if s := state(t, st, "saga"); s.Status != "enriched" {
		t.Errorf("%+v", s)
	}
}

// Task 330.
func TestASeriesWithNoMatchIsAskedAboutAgain(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	drain(t, w)
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
	fake.issues[49019] = []comicvine.Issue{{ID: 1, Number: "1", Title: "One"}}

	ago := func(days int) {
		t.Helper()
		if _, err := st.DB().Exec(`UPDATE enrichment_state SET last_attempt_at = ?`, time.Now().AddDate(0, 0, -days).UnixMilli()); err != nil {
			t.Fatal(err)
		}
		drain(t, w)
	}
	ago(20)
	if s := state(t, st, "saga"); s.Status != "unmatched" {
		t.Fatalf("asked again after 20 days: %+v", s)
	}
	fake.searchErr = comicvine.ErrDown
	if _, err := st.DB().Exec(`UPDATE enrichment_state SET last_attempt_at = ?`, time.Now().AddDate(0, 0, -22).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.processOne(); err == nil {
		t.Fatal("not asked again after 22 days")
	}
	fake.searchErr = nil
	if n, err := st.NextQueuedEnrichment(time.Now().Add(61*time.Minute).UnixMilli(), false); err != nil || n == nil {
		t.Errorf("ComicVine was down, and it isn't tried again in an hour: %v", err)
	}
	ago(22)
	if s := state(t, st, "saga"); s.Status != "enriched" {
		t.Fatalf("after 22 days: %+v", s)
	}
}

func TestSeriesAPersonDecidedAreNotAskedAboutAgain(t *testing.T) {
	st, fake, w := matchedSaga(t)
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	for _, decide := range []func(string) error{w.Reset, w.NoMatch} {
		if err := decide("saga"); err != nil {
			t.Fatal(err)
		}
		if n, err := st.NextQueuedEnrichment(time.Now().AddDate(1, 0, 0).UnixMilli(), false); n != nil || err != nil {
			t.Errorf("%+v, %v", n, err)
		}
	}
}

// Task 340: a series that still comes out gets what ComicVine added since.
func TestARunningSeriesIsRefreshed(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	if err := st.ReplaceIssues("saga", []store.Issue{issue("s1", "1"), issue("s2", "2"), issue("s3", "3")}); err != nil {
		t.Fatal(err)
	}
	recent := time.Now().AddDate(0, -1, 0).Format(time.DateOnly)
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
	fake.issues[49019] = []comicvine.Issue{{ID: 1, Number: "1", Title: "One", Summary: "Then."}, {ID: 2, Number: "2", CoverDate: recent}, {ID: 3, Number: "3"}}
	drain(t, w)
	mine := "Mine"
	if err := st.UpdateIssueMetadata("s3", store.IssueMetadataPatch{Title: &mine}); err != nil {
		t.Fatal(err)
	}
	if r, err := st.NextMatchRefresh(time.Now().AddDate(0, 0, 29)); r != nil || err != nil {
		t.Fatalf("due after 29 days: %+v, %v", r, err)
	}
	if r, err := st.NextMatchRefresh(time.Now().AddDate(0, 0, 31)); r == nil || err != nil {
		t.Fatalf("not due after 31 days: %v", err)
	}

	fake.issues[49019] = []comicvine.Issue{{ID: 1, Number: "1", Title: "One"}, {ID: 2, Number: "2", Title: "Two", CoverDate: recent}, {ID: 3, Number: "3", Title: "Three"}}
	makeDue(t, st)
	drain(t, w)
	d := details(t, st)
	if d["s2"].Title != "Two" || d["s3"].Title != "Mine" || d["s1"].Summary != "Then." {
		t.Errorf("%+v", d)
	}
	if r, _ := st.NextMatchRefresh(time.Now().AddDate(0, 0, 31)); r == nil {
		t.Error("only refreshed once")
	}

	// It ended. That is the last time.
	fake.issues[49019][1].CoverDate = "2013-01-01"
	makeDue(t, st)
	drain(t, w)
	if r, _ := st.NextMatchRefresh(time.Now().AddDate(1, 0, 0)); r != nil {
		t.Error("a finished series is still asked about")
	}
}

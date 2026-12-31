package enrichment

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

type fakeVine struct {
	searchResults map[string][]comicvine.Volume
	volumes       map[int]*comicvine.VolumeDetail
	issues        map[int][]comicvine.Issue
	searchErr     error
	volumeErr     error
	refreshErr    error
	refreshed     int
	volumeOf      map[int]int // by issue
	lookups       int
	details       map[int]*comicvine.IssueDetail // nil: no questions about single issues are left
	detailsAsked  []int
	detailErr     error
}

func (f *fakeVine) SearchVolumes(name string) ([]comicvine.Volume, error) {
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	return f.searchResults[name], nil
}
func (f *fakeVine) GetVolume(id int) (*comicvine.VolumeDetail, error) {
	if f.volumeErr != nil {
		return nil, f.volumeErr
	}
	v, ok := f.volumes[id]
	if !ok {
		return nil, errors.New("no such volume")
	}
	return v, nil
}
func (f *fakeVine) ListVolumeIssues(id int) ([]comicvine.Issue, error) { return f.issues[id], nil }
func (f *fakeVine) SavedVolume(int) *comicvine.Volume                  { return nil }
func (f *fakeVine) SavedIssues(id int) []comicvine.Issue               { return f.issues[id] }
func (f *fakeVine) RefreshVolumeIssues(id int) ([]comicvine.Issue, error) {
	f.refreshed++
	if f.refreshErr != nil {
		return nil, f.refreshErr
	}
	return f.issues[id], nil
}
func (f *fakeVine) IssueVolume(id int) (int, error) {
	f.lookups++
	if v, ok := f.volumeOf[id]; ok {
		return v, nil
	}
	return 0, errors.New("comicvine: API error 101: Object Not Found")
}
func (f *fakeVine) GetIssue(id int) (*comicvine.IssueDetail, error) {
	if f.detailErr != nil {
		return nil, f.detailErr
	}
	f.detailsAsked = append(f.detailsAsked, id)
	if d := f.details[id]; d != nil {
		return d, nil
	}
	return nil, comicvine.ErrNotFound
}
func (f *fakeVine) Available(k comicvine.Kind) int {
	if k == comicvine.Lookups && f.details == nil {
		return 0
	}
	return 999
}
func (f *fakeVine) FreeAt(comicvine.Kind, int) time.Time {
	return time.Now().Add(20 * time.Minute)
}

func newWorkerTest(t *testing.T) (*store.Store, *fakeVine, *Worker) {
	t.Helper()
	st, err := store.NewStore(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := &fakeVine{
		searchResults: map[string][]comicvine.Volume{},
		volumes:       map[int]*comicvine.VolumeDetail{},
		issues:        map[int][]comicvine.Issue{},
	}
	return st, fake, NewWorker(st, fake)
}

func seed(t *testing.T, st *store.Store, id, name string, year, count int) {
	t.Helper()
	if err := st.UpsertSeries(store.Series{ID: id, Name: name, FolderPath: "/" + id, IssueCount: count, Year: year}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceIssues(id, []store.Issue{
		{ID: id + "-001", SeriesID: id, Filename: name + " 001.cbz", Number: "001", Position: 0},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnqueueMissingEnrichment(); err != nil {
		t.Fatal(err)
	}
}

func sagaVolume() comicvine.Volume {
	return comicvine.Volume{ID: 49019, Name: "Saga", StartYear: 2012, Publisher: "Image", CountOfIssues: 66, Description: "Epic."}
}

func TestProcessOneAutoEnriches(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	fake.volumes[49019] = &comicvine.VolumeDetail{
		Volume:   sagaVolume(),
		Creators: []comicvine.Creator{{Name: "Brian K. Vaughan", Role: "writer"}},
	}
	fake.issues[49019] = []comicvine.Issue{
		{ID: 1000, Number: "1", Title: "Chapter One", Summary: "It begins.", CoverDate: "2012-03-14"},
	}

	did, err := w.processOne()
	if err != nil || !did {
		t.Fatalf("processOne = %v, %v", did, err)
	}

	state, err := st.GetEnrichmentState("saga")
	if err != nil || state.Status != "enriched" {
		t.Fatalf("expected enriched, got %+v err %v", state, err)
	}
	e, err := st.GetSeriesEnrichment("saga")
	if err != nil {
		t.Fatal(err)
	}
	if e.VolumeID != 49019 || e.Status != "auto" || e.Publisher != "Image" {
		t.Fatalf("unexpected enrichment %+v", e)
	}
	var creators []store.Creator
	if err := json.Unmarshal([]byte(e.Creators), &creators); err != nil || len(creators) != 1 {
		t.Fatalf("bad creators JSON %q", e.Creators)
	}
	// Issue "001" matched ComicVine "1" via number normalization.
	im, err := st.ListIssueEnrichmentForSeries("saga")
	if err != nil {
		t.Fatal(err)
	}
	if im["saga-001"].Title != "Chapter One" {
		t.Fatalf("expected issue enrichment, got %+v", im)
	}
}

func TestWorkerStoresCreatorID(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	fake.volumes[49019] = &comicvine.VolumeDetail{
		Volume:   sagaVolume(),
		Creators: []comicvine.Creator{{ID: 7, Name: "A", Role: "writer"}},
	}
	fake.issues[49019] = []comicvine.Issue{}

	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	e, err := st.GetSeriesEnrichment("saga")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.Creators, `"id":7`) {
		t.Fatalf("expected creators JSON to contain id:7, got %q", e.Creators)
	}
}

func TestProcessOneAmbiguousStoresCandidates(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "batman", "Batman", 2011, 1)
	fake.searchResults["Batman"] = []comicvine.Volume{
		{ID: 1, Name: "Batman", StartYear: 2011, CountOfIssues: 57},
		{ID: 2, Name: "Batman", StartYear: 2011, CountOfIssues: 60},
	}

	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	state, err := st.GetEnrichmentState("batman")
	if err != nil || state.Status != "pending_review" {
		t.Fatalf("expected pending_review, got %+v err %v", state, err)
	}
	var cands []Candidate
	if err := json.Unmarshal([]byte(state.Candidates), &cands); err != nil || len(cands) != 2 {
		t.Fatalf("bad candidates %q", state.Candidates)
	}
	if cands[0].VolumeID == 0 || cands[0].Name != "Batman" {
		t.Fatalf("unexpected candidate %+v", cands[0])
	}
}

func TestProcessOneNoResultsUnmatched(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "zzz", "Zzyzx Quarterly", 0, 1)
	fake.searchResults["Zzyzx Quarterly"] = nil

	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	state, _ := st.GetEnrichmentState("zzz")
	if state.Status != "unmatched" {
		t.Fatalf("expected unmatched, got %+v", state)
	}
}

func TestProcessOneSearchErrorLeavesQueuedWithAttempt(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	fake.searchErr = errors.New("boom")

	if _, err := w.processOne(); err == nil {
		t.Fatal("expected error to propagate")
	}
	state, _ := st.GetEnrichmentState("saga")
	if state.Status != "queued" || state.Attempts != 1 {
		t.Fatalf("expected queued attempts=1, got %+v", state)
	}
}

func TestProcessOneAppliesChosenVolume(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "batman", "Batman", 2011, 1)
	fake.volumes[2] = &comicvine.VolumeDetail{
		Volume: comicvine.Volume{ID: 2, Name: "Batman", StartYear: 2011, Publisher: "DC Comics", CountOfIssues: 60},
	}
	if err := st.SetEnrichmentChosen("batman", 2); err != nil {
		t.Fatal(err)
	}

	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	e, err := st.GetSeriesEnrichment("batman")
	if err != nil {
		t.Fatal(err)
	}
	if e.VolumeID != 2 || e.Status != "confirmed" {
		t.Fatalf("expected confirmed volume 2, got %+v", e)
	}
}

func TestProcessOneIdleEnqueuesNewSeries(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	_ = fake
	// Series exists but was never enqueued (simulates post-scan growth).
	if err := st.UpsertSeries(store.Series{ID: "new", Name: "New Series", FolderPath: "/new", IssueCount: 1}); err != nil {
		t.Fatal(err)
	}
	did, err := w.processOne()
	if err != nil || !did {
		t.Fatalf("expected idle pass to enqueue, got %v %v", did, err)
	}
	state, err := st.GetEnrichmentState("new")
	if err != nil || state.Status != "queued" {
		t.Fatalf("expected queued, got %+v err %v", state, err)
	}
}

func TestSnippetRuneSafe(t *testing.T) {
	// Build a 300-rune string from multi-byte runes ('é' = 2 bytes each).
	s := string([]rune(func() []rune {
		r := make([]rune, 300)
		for i := range r {
			r[i] = 'é'
		}
		return r
	}()))
	got := Snippet(s, 200)
	runes := []rune(got)
	// Should be 200 runes + the ellipsis character (1 rune).
	if len(runes) != 201 {
		t.Fatalf("expected 201 runes (200 + ellipsis), got %d", len(runes))
	}
	for i, r := range runes[:200] {
		if r == '�' {
			t.Fatalf("replacement char at rune position %d", i)
		}
	}
}

func TestStopTwiceDoesNotPanic(t *testing.T) {
	_, _, w := newWorkerTest(t)
	w.Stop()
	w.Stop() // must not panic
}

// One typed detail used to keep a series from ever being looked up.
func TestATypedDetailStaysAndTheSeriesIsMatched(t *testing.T) {
	text := func(s string) *string { return &s }
	year := 2012
	for _, c := range []struct {
		what  string
		typed store.SeriesMetadataPatch
		check func(e *store.SeriesEnrichment) bool
	}{
		{"publisher", store.SeriesMetadataPatch{Publisher: text("My Press")},
			func(e *store.SeriesEnrichment) bool { return e.Publisher == "My Press" && e.Description == "Epic." }},
		{"writer", store.SeriesMetadataPatch{Writer: text("Me")},
			func(e *store.SeriesEnrichment) bool {
				return strings.Contains(e.Creators, `"Me"`) && !strings.Contains(e.Creators, "CV Author") && e.Publisher == "Image"
			}},
		{"description", store.SeriesMetadataPatch{Description: text("Mine")},
			func(e *store.SeriesEnrichment) bool { return e.Description == "Mine" && e.Publisher == "Image" }},
		{"year", store.SeriesMetadataPatch{Year: &year},
			func(e *store.SeriesEnrichment) bool { return e.StartYear == 2012 }},
	} {
		for _, old := range []bool{false, true} { // given up on by an older version
			st, fake, w := newWorkerTest(t)
			seed(t, st, "saga", "Saga", 2012, 1)
			if err := st.UpdateSeriesMetadata("saga", c.typed); err != nil {
				t.Fatal(err)
			}
			if old {
				if err := st.SetEnrichmentStatus("saga", "skipped_manual"); err != nil {
					t.Fatal(err)
				}
				if err := st.RequeueTypedSeries(); err != nil {
					t.Fatal(err)
				}
			}
			fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
			fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume(), Creators: []comicvine.Creator{{Name: "CV Author", Role: "writer"}}}
			fake.issues[49019] = []comicvine.Issue{{ID: 1, Number: "1", Title: "One"}}
			drain(t, w)
			e, err := st.GetSeriesEnrichment("saga")
			if err != nil || e.VolumeID != 49019 || !c.check(e) {
				t.Errorf("%s, old %v: %+v, %v", c.what, old, e, err)
			}
			if d := details(t, st)["saga-001"]; d.Title != "One" {
				t.Errorf("%s, old %v: the issue got %+v", c.what, old, d)
			}
		}
	}
}

// The year someone typed is when the series began, whatever its folder says.
func TestATypedYearGoesBeforeTheFolders(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "b", "Batman (2016)", 0, 1)
	year := 2011
	if err := st.UpdateSeriesMetadata("b", store.SeriesMetadataPatch{Year: &year}); err != nil {
		t.Fatal(err)
	}
	fake.searchResults["Batman"] = []comicvine.Volume{vol(1, "Batman", 2016, 163), vol(2, "Batman", 2011, 53)}
	fake.volumes[2] = &comicvine.VolumeDetail{Volume: vol(2, "Batman", 2011, 53)}
	drain(t, w)
	if e, err := st.GetSeriesEnrichment("b"); err != nil || e.VolumeID != 2 {
		t.Errorf("matched to %+v, %v", e, err)
	}
}

// A series confirmed from GCD has no ComicVine volume. The worker must not
// go looking for one live — it would write an 'auto' row over the confirmed
// GCD enrichment. searchErr proves no search happened.
func TestProcessOneSkipsConfirmedNonComicVineSeries(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "jurgens", "Action Comics by Dan Jurgens Omnibus", 2025, 1)
	if err := st.UpsertSeriesMatch(store.SeriesMatch{
		SeriesID: "jurgens", Source: store.SourceGCD, VolumeID: "226636",
		State: store.MatchStateConfirmed, ConfirmedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	fake.searchErr = errors.New("must not search ComicVine for a GCD series")

	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	e, err := st.GetEnrichmentState("jurgens")
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != "skipped" {
		t.Fatalf("expected skipped, got %+v", e)
	}
}

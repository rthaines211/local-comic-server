package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/match"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/store"
)

type queue struct {
	Items       []ReviewItem `json:"items"`
	Waiting     int          `json:"waiting"`
	Problem     string       `json:"problem"`
	ContinuesAt int64        `json:"continues_at"`
}

func (e *reviewEnv) queue(t *testing.T) (q queue) {
	t.Helper()
	w := e.do("GET", "/review", "")
	if err := json.Unmarshal(w.Body.Bytes(), &q); w.Code != 200 || err != nil {
		t.Fatalf("GET /review = %d %s", w.Code, w.Body)
	}
	return q
}

func (q queue) likely() []acceptItem {
	var out []acceptItem
	for _, i := range q.Items {
		if i.Likely {
			out = append(out, acceptItem{i.SeriesID, i.GuessSource, i.GuessVolumeID})
		}
	}
	return out
}

func body(items []acceptItem) string {
	b, _ := json.Marshal(map[string]any{"items": items})
	return string(b)
}

// Task 334 with only a key: forty in one go, and all of them back.
func TestKeyAcceptAllLikelyAndUndo(t *testing.T) {
	e := newKeyEnv(t)
	pend := func(id, name string, issues int, cands ...enrichment.Candidate) {
		must(t, e.st.UpsertSeries(store.Series{ID: id, Name: name, FolderPath: "/c/" + name, IssueCount: issues}))
		b, _ := json.Marshal(cands)
		must(t, e.st.SetEnrichmentState(id, "queued", 0))
		must(t, e.st.SetEnrichmentCandidates(id, string(b)))
	}
	for i := range 40 {
		name := fmt.Sprintf("Tale %d", i)
		pend(fmt.Sprintf("t%02d", i), name+" (2012)", 6,
			enrichment.Candidate{VolumeID: 100 + i, Name: name, StartYear: 2012, IssueCount: 5},
			enrichment.Candidate{VolumeID: 900 + i, Name: name, StartYear: 1980, IssueCount: 1})
	}
	pend("batman", "Batman", 5, enrichment.Candidate{VolumeID: 1, Name: "Batman", StartYear: 1940, IssueCount: 715},
		enrichment.Candidate{VolumeID: 2, Name: "Batman", StartYear: 2016, IssueCount: 163})
	pend("french", "Conte (2012) (French)", 5, enrichment.Candidate{VolumeID: 3, Name: "Conte", StartYear: 2012, IssueCount: 5, Publisher: "Image"})

	likely := e.queue(t).likely()
	if len(likely) != 40 {
		t.Fatalf("%d likely", len(likely))
	}
	// One was decided otherwise since the list was looked over.
	must(t, e.st.SetEnrichmentState("t07", "skipped", 0))
	var a acceptAnswer
	json.Unmarshal([]byte(e.post(t, "/review/accept", body(likely), 200)), &a)
	if len(a.Done) != 39 || len(a.Failed) != 1 || a.Failed[0] != "t07" {
		t.Fatalf("%+v", a)
	}
	if q := e.queue(t); len(q.Items) != 2 {
		t.Errorf("%d left in the queue", len(q.Items))
	}
	if m := e.match(t, "t01"); m.State != "matched" || m.Match.Name != "Tale 1" || m.Match.VolumeID != "101" {
		t.Errorf("accepted, details to come: %+v", m)
	}
	if s, _ := e.st.NextQueuedEnrichment(time.Now().UnixMilli(), false); s == nil || s.ChosenVolumeID == 0 {
		t.Errorf("accepted ones go first: %+v", s)
	}
	json.Unmarshal([]byte(e.post(t, "/review/accept/undo", body(likely), 200)), &a)
	if len(a.Done) != 39 {
		t.Errorf("undo: %+v", a)
	}
	if q := e.queue(t); len(q.Items) != 41 || len(q.likely()) != 39 {
		t.Errorf("after undo: %d, %d likely", len(q.Items), len(q.likely()))
	}
	for _, bad := range []string{`{}`, `x`, body(make([]acceptItem, 101))} {
		e.post(t, "/review/accept", bad, 400)
	}
	// Not what was offered.
	json.Unmarshal([]byte(e.post(t, "/review/accept", body([]acceptItem{{"batman", "comicvine", "77"}}), 200)), &a)
	if len(a.Done) != 0 {
		t.Errorf("a volume nobody offered: %+v", a)
	}
}

// Task 334 with a matching data file.
func TestDataAcceptLikelyAndUndo(t *testing.T) {
	e := newReviewEnv(t)
	addSagaTwo(t, e)
	id, issue := e.seed(t, "Saga (2012)", store.MatchStateHighConfidence, "49019", "317966")
	unsure, _ := e.seed(t, "Else (2012)", store.MatchStateAmbiguous, "49019", "317966")
	before := e.everything(t, id)
	likely := e.queue(t).likely()
	if len(likely) != 1 || likely[0].SeriesID != id {
		t.Fatalf("%+v", likely)
	}
	if _, err := e.st.GetSeriesMatch(unsure); err != nil {
		t.Fatal(err)
	}
	e.post(t, "/review/accept", body(likely), 200)
	if e.title(t, id, issue) == "" || e.match(t, id).State != "matched" {
		t.Error("not matched")
	}
	e.post(t, "/review/accept/undo", body(likely), 200)
	if e.title(t, id, issue) != "" || len(e.queue(t).likely()) != 1 {
		t.Errorf("not taken back\n%s\n%s", before, e.everything(t, id))
	}
}

// Task 335.
func TestQueueSaysWhyComicVineIsntAnswering(t *testing.T) {
	for status, want := range map[int]string{503: "down", 420: "limit", 401: "key"} {
		e := newKeyEnv(t)
		e.site.status = status
		e.do("GET", "/review/search?q=night", "")
		if q := e.queue(t); q.Problem != want || q.Waiting != 1 {
			t.Errorf("%d: %+v", status, q)
		}
	}
}

// Task 344.
func TestAnUnreadableDataFileIsNamed(t *testing.T) {
	e := newReviewEnv(t)
	e.a.Match = nil
	path := filepath.Join(t.TempDir(), "mine.db")
	_, err := localcv.Open(path)
	e.a.DataFile = DataFileFrom(path, err)
	if w := e.do("GET", "/review", ""); w.Code != 412 || !strings.Contains(w.Body.String(), "mine.db") || strings.Contains(w.Body.String(), "API key") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/admin/match/data", ""); !strings.Contains(w.Body.String(), `"problem":"missing"`) || !strings.Contains(w.Body.String(), `mine.db`) {
		t.Error(w.Body)
	}
	k := newKeyEnv(t)
	if w := k.do("GET", "/admin/match/data", ""); strings.TrimSpace(w.Body.String()) != `{"path":""}` {
		t.Error(w.Body)
	}
}

func files(t *testing.T, root string) (out string) {
	t.Helper()
	filepath.Walk(root, func(p string, i os.FileInfo, err error) error {
		if err == nil {
			out += fmt.Sprintln(p, i.Size(), i.ModTime().UnixNano())
		}
		return nil
	})
	return out
}

// Task 321: a new matching data file fills the Inbox by itself. No file changes,
// and nothing a person decided does.
func TestANewDataFileFillsTheInbox(t *testing.T) {
	a, st, lib := pipeAdmin(t, nil)
	a.Events = NewEventHub()
	a.DataFile = DataFile{Path: "/d.db", stamp: "one"}
	saga := func(folder string) string {
		pipeCBZ(t, filepath.Join(lib, folder, "Saga 001.cbz"), []byte(folder))
		return addSeries(t, st, lib, folder, map[string]string{"Saga 001.cbz": "1"})
	}
	guess, theirs, none, picked, byKey := saga("Saga (2012)"), saga("Saga (2012) mine"), saga("Saga (2012) no"), saga("Saga (2012) pick"), saga("Saga (2012) key")
	must(t, st.UpsertSeriesMatch(store.SeriesMatch{SeriesID: theirs, Source: store.SourceComicVine, VolumeID: "5", State: store.MatchStateAmbiguous, Method: match.MethodHumanVolume, UpdatedAt: 7}))
	must(t, st.SetEnrichmentState(none, "skipped", 0)) // "no match", said with only a key
	must(t, st.UpsertSeriesMatch(store.SeriesMatch{SeriesID: picked, Source: store.SourceComicVine, VolumeID: "9", State: store.MatchStateAmbiguous, UpdatedAt: 7}))
	must(t, st.ConfirmSeriesMatch(picked, 7))
	must(t, st.UpsertSeriesEnrichment(store.SeriesEnrichment{SeriesID: byKey, VolumeID: 777, VolumeName: "Newer than the file", Creators: "[]", Status: "confirmed", EnrichedAt: 1}))
	was := files(t, lib)

	must(t, a.keepMatched(context.Background()))
	get := func(id string) *store.SeriesMatch {
		m, err := st.GetSeriesMatch(id)
		must(t, err)
		return m
	}
	if m := get(guess); m.State != store.MatchStateHighConfidence || m.VolumeID != "49019" {
		t.Errorf("guess: %+v", m)
	}
	if m := get(theirs); m.VolumeID != "5" || m.UpdatedAt != 7 {
		t.Errorf("a volume someone chose: %+v", m)
	}
	if m := get(none); !m.DontMatch || m.VolumeID != "" {
		t.Errorf("said to have none: %+v", m)
	}
	if m := get(picked); m.State != store.MatchStateConfirmed || m.VolumeID != "9" {
		t.Errorf("confirmed: %+v", m)
	}
	if m := get(byKey); m.State != store.MatchStateConfirmed || m.VolumeID != "777" || m.ConfirmedBy != "human" {
		t.Errorf("matched with the key: %+v", m)
	}
	if e, err := st.GetSeriesEnrichment(byKey); err != nil || e.VolumeName != "Newer than the file" {
		t.Errorf("its details: %+v %v", e, err)
	}
	if files(t, lib) != was {
		t.Error("files changed")
	}

	// The same file again: only what a scan finds.
	stamp := get(guess).UpdatedAt
	time.Sleep(5 * time.Millisecond)
	must(t, a.keepMatched(context.Background()))
	if get(guess).UpdatedAt != stamp {
		t.Error("matched again for nothing")
	}
	added := saga("Saga")
	must(t, a.keepMatched(context.Background()))
	if get(added).VolumeID == "" || get(guess).UpdatedAt != stamp {
		t.Errorf("a new series, and only that: %+v, %+v, was %d", get(added), get(guess), stamp)
	}
	must(t, st.AddPipelinePending(guess))
	must(t, a.keepMatched(context.Background()))
	if get(guess).UpdatedAt == stamp {
		t.Error("a series with new comics")
	}
	if n, _ := st.ListPipelinePending(); len(n) != 6 {
		t.Errorf("the pipeline's own list: %v", n)
	}
}

package admin

import (
	"archive/zip"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/store"
)

// vineSite stands in for comicvine.gamespot.com: two made-up series called
// Night Courier, and one called Paper Moons.
type vineSite struct {
	status int // != 0: every answer is this
	mu     sync.Mutex
	paths  []string
}

// asked is what it was asked for so far.
func (v *vineSite) asked() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.paths)
}

// quiet waits until the worker has stopped asking, and returns how often it did.
func (v *vineSite) quiet() int {
	n := len(v.asked())
	for {
		time.Sleep(150 * time.Millisecond)
		now := len(v.asked())
		if now == n {
			return n
		}
		n = now
	}
}

func (v *vineSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	v.paths = append(v.paths, r.URL.Path)
	v.mu.Unlock()
	if v.status != 0 {
		w.WriteHeader(v.status)
		return
	}
	ok := func(results string) {
		fmt.Fprintf(w, `{"status_code":1,"error":"OK","number_of_total_results":2,"results":%s}`, results)
	}
	vol := func(id int, name, year, pub string, n int, extra string) string {
		return fmt.Sprintf(`{"id":%d,"name":%q,"start_year":%q,"count_of_issues":%d,"description":"<p>About %d</p>",
			"publisher":{"name":%q},"image":{"medium_url":"https://img/%d.jpg"}%s}`, id, name, year, n, id, pub, id, extra)
	}
	switch p := r.URL.Path; {
	case p == "/search/" && strings.Contains(strings.ToLower(r.URL.Query().Get("query")), "night"):
		ok("[" + vol(11, "Night Courier", "1988", "Old Press", 4, "") + "," + vol(12, "Night Courier", "2019", "New Press", 12, "") + "]")
	case p == "/search/":
		ok("[]")
	case p == "/volume/4050-11/":
		ok(vol(11, "Night Courier", "1988", "Old Press", 4, `,"person_credits":[{"id":1,"name":"Ada Old","role":"writer"}]`))
	case p == "/volume/4050-12/":
		ok(vol(12, "Night Courier", "2019", "New Press", 12, `,"person_credits":[{"id":2,"name":"Ben New","role":"writer"}]`))
	case p == "/issues/" && r.URL.Query().Get("filter") == "volume:11":
		ok(`[{"id":111,"issue_number":"1","name":"Old One","cover_date":"1988-01-01"},{"id":112,"issue_number":"2","name":"Old Two","cover_date":"1988-02-01"}]`)
	case p == "/issues/" && r.URL.Query().Get("filter") == "volume:12":
		ok(`[{"id":121,"issue_number":"1","name":"New One","cover_date":"2019-01-01"}]`)
	default:
		http.NotFound(w, r)
	}
}

type keyEnv struct {
	*reviewEnv
	site *vineSite
	file string
}

// newKeyEnv has a key and no matching data: a downloaded LCS. Its one series,
// Night Courier (2019), has issues 1 and 2 on disk, the first half read.
func newKeyEnv(t *testing.T) *keyEnv {
	t.Helper()
	st, err := store.NewStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	site := &vineSite{}
	srv := httptest.NewServer(site)
	t.Cleanup(srv.Close)
	client := comicvine.New("k", t.TempDir())
	client.NoPause()
	client.BaseURL = srv.URL
	a := &Admin{Store: st, Vine: enrichment.NewWorker(st, client), CoverDir: t.TempDir(), ScanState: NewScanState()}
	mux := http.NewServeMux()
	a.RegisterAPI(mux)
	e := &keyEnv{reviewEnv: &reviewEnv{a: a, st: st, mux: mux}, site: site}

	folder := filepath.Join(t.TempDir(), "Night Courier (2019)")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	e.file = filepath.Join(folder, "Night Courier 001.cbz")
	if err := os.WriteFile(e.file, []byte("made up"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, st.UpsertSeries(store.Series{ID: "nc", Name: "Night Courier (2019)", FolderPath: folder, IssueCount: 2, Year: 2019}))
	must(t, st.ReplaceIssues("nc", []store.Issue{
		{ID: "nc-1", SeriesID: "nc", Filename: "Night Courier 001.cbz", Number: "001"},
		{ID: "nc-2", SeriesID: "nc", Filename: "Night Courier 002.cbz", Number: "002", Position: 1},
	}))
	must(t, st.UpsertProgress(store.Progress{ComicID: "nc-1", CurrentPage: 7, TotalPages: 20}))
	return e
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (e *reviewEnv) post(t *testing.T, path, body string, want int) string {
	t.Helper()
	w := e.do("POST", path, body)
	if w.Code != want {
		t.Fatalf("POST %s = %d, want %d: %s", path, w.Code, want, w.Body)
	}
	return w.Body.String()
}

func (e *reviewEnv) match(t *testing.T, id string) SeriesMatchInfo {
	t.Helper()
	w := e.do("GET", "/review/"+id, "")
	var m SeriesMatchInfo
	if err := json.Unmarshal(w.Body.Bytes(), &m); w.Code != 200 || err != nil {
		t.Fatalf("GET /review/%s = %d: %s", id, w.Code, w.Body)
	}
	return m
}

func (e *keyEnv) titles(t *testing.T) string {
	t.Helper()
	m, err := e.st.ListIssueEnrichmentForSeries("nc")
	must(t, err)
	return m["nc-1"].Title + "|" + m["nc-2"].Title
}

func TestKeyPickReplacesAWrongMatch(t *testing.T) {
	e := newKeyEnv(t)
	if m := e.match(t, "nc"); m.State != matchWaiting || m.Name != "Night Courier (2019)" {
		t.Fatalf("before = %+v", m)
	}
	e.post(t, "/review/nc/volume", `{"source":"comicvine","volume_id":"11"}`, 204)
	if m := e.match(t, "nc"); m.State != matchMatched || m.Auto || m.Match.VolumeID != "11" || m.Match.CoverURL != "https://img/11.jpg" {
		t.Fatalf("first pick = %+v %+v", m, m.Match)
	}
	if got := e.titles(t); got != "Old One|Old Two" {
		t.Fatalf("titles = %s", got)
	}

	// A person's match isn't replaced unless they say so.
	e.post(t, "/review/nc/volume", `{"source":"comicvine","volume_id":"12"}`, 409)
	e.post(t, "/review/nc/volume", `{"source":"comicvine","volume_id":"12","replace":true}`, 204)
	m := e.match(t, "nc")
	if m.State != matchMatched || m.Match.Year != "2019" || m.Match.Publisher != "New Press" || m.Match.IssueCount != 12 {
		t.Fatalf("second pick = %+v %+v", m, m.Match)
	}
	// Issue 2 isn't in the new series: the old one's title must not stay.
	if got := e.titles(t); got != "New One|" {
		t.Errorf("titles = %s", got)
	}
	en, err := e.st.GetSeriesEnrichment("nc")
	must(t, err)
	if !strings.Contains(en.Creators, "Ben New") || strings.Contains(en.Creators, "Ada Old") {
		t.Errorf("creators = %s", en.Creators)
	}
	// Both comics wait to be written, for when writing is turned on.
	if n, _, err := e.st.WritebackWaiting(); err != nil || n != 2 {
		t.Errorf("%d comics wait to be written %v, want 2", n, err)
	}
	e.untouched(t)
}

// untouched checks what a match must never change.
func (e *keyEnv) untouched(t *testing.T) {
	t.Helper()
	p, err := e.st.GetProgress("nc-1")
	if err != nil || p.CurrentPage != 7 {
		t.Errorf("progress = %+v %v", p, err)
	}
	if b, err := os.ReadFile(e.file); err != nil || string(b) != "made up" {
		t.Errorf("the comic file changed: %q %v", b, err)
	}
}

func TestKeyUnsureSeriesAreListedWithTheirCandidates(t *testing.T) {
	e := newKeyEnv(t)
	must(t, e.st.UpsertSeries(store.Series{ID: "pm", Name: "Paper Moons", FolderPath: "/pm"}))
	must(t, e.st.UpsertSeries(store.Series{ID: "zz", Name: "Zed", FolderPath: "/zz"}))
	must(t, e.st.UpsertSeries(store.Series{ID: "new", Name: "Just Added", FolderPath: "/new"})) // the worker hasn't seen it
	for id, st := range map[string]string{"nc": "queued", "pm": "unmatched", "zz": "queued"} {
		must(t, e.st.SetEnrichmentState(id, st, 0))
	}
	cands, _ := json.Marshal([]enrichment.Candidate{
		{VolumeID: 12, Name: "Night Courier", StartYear: 2019, Publisher: "New Press", IssueCount: 12, CoverURL: "https://img/12.jpg"},
		{VolumeID: 11, Name: "Night Courier", StartYear: 1988, Publisher: "Old Press", IssueCount: 4},
	})
	must(t, e.st.SetEnrichmentCandidates("nc", string(cands)))

	w := e.do("GET", "/review", "")
	var out struct {
		Count, Waiting int
		Problem        string
		Items          []ReviewItem
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Count != 2 || out.Waiting != 2 || out.Problem != "" {
		t.Fatalf("list = %s", w.Body)
	}
	nc, pm := out.Items[0], out.Items[1]
	if nc.State != "ambiguous" || nc.GuessVolumeID != "12" || nc.GuessYear != "2019" || len(nc.Candidates) != 2 || nc.Candidates[1].Publisher != "Old Press" {
		t.Errorf("nc = %+v", nc)
	}
	if pm.State != "no_match" || pm.GuessVolumeID != "" || len(pm.Candidates) != 0 {
		t.Errorf("pm = %+v", pm)
	}
	if e.match(t, "nc").State != matchUnsure || e.match(t, "pm").State != matchNone {
		t.Error("states differ from the list's")
	}

	// Its guess is right, then an undo puts it back with the same choices.
	e.post(t, "/review/pm/confirm", "", 400)
	e.post(t, "/review/nc/confirm", "", 204)
	if m := e.match(t, "nc"); m.State != matchMatched || m.Match.VolumeID != "12" {
		t.Fatalf("confirmed = %+v", m)
	}
	e.post(t, "/review/nc/reset", "", 204)
	if m := e.match(t, "nc"); m.State != matchUnsure || m.Match != nil {
		t.Fatalf("undone = %+v", m)
	}
	if l := e.list(t); l.Count != 2 || l.Items[0]["candidates"] == nil {
		t.Errorf("list after undo = %+v", l)
	}

	// None of these.
	e.post(t, "/review/nc/dont-match", "", 204)
	if m := e.match(t, "nc"); m.State != matchSkipped || e.list(t).Count != 1 {
		t.Errorf("skipped = %+v", m)
	}
	e.untouched(t)
}

func TestKeyNoMatchKeepsTypedDetails(t *testing.T) {
	e := newKeyEnv(t)
	e.post(t, "/review/nc/volume", `{"volume_id":"11"}`, 204)
	mine := "My own words"
	must(t, e.st.UpdateSeriesMetadata("nc", store.SeriesMetadataPatch{Description: &mine}))

	e.post(t, "/review/nc/volume", `{"volume_id":"12","replace":true}`, 204)
	en, err := e.st.GetSeriesEnrichment("nc")
	must(t, err)
	if en.Description != mine || en.Publisher != "New Press" {
		t.Errorf("after another pick: %+v", en)
	}
	e.post(t, "/review/nc/dont-match", "", 204)
	en, err = e.st.GetSeriesEnrichment("nc")
	must(t, err)
	if en.Description != mine || en.Publisher != "" || en.VolumeID != 0 || en.StartYear != 0 || e.titles(t) != "|" {
		t.Errorf("after no match: %+v, titles %s", en, e.titles(t))
	}
	if m := e.match(t, "nc"); m.State != matchSkipped {
		t.Errorf("state = %s", m.State)
	}
}

func TestKeySearchPutsTheLikeliestFirst(t *testing.T) {
	e := newKeyEnv(t)
	first := func(url string) string {
		w := e.do("GET", url, "")
		var hits []VolumeHit
		if err := json.Unmarshal(w.Body.Bytes(), &hits); err != nil || len(hits) != 2 {
			t.Fatalf("%s = %d %s", url, w.Code, w.Body)
		}
		return hits[0].VolumeID
	}
	if got := first("/review/search?q=night+courier"); got != "11" {
		t.Errorf("ComicVine's order: first = %s", got)
	}
	if got := first("/review/search?q=night+courier&series=nc"); got != "12" {
		t.Errorf("for the 2019 series: first = %s", got)
	}
	if w := e.do("GET", "/review/search?q=nothing", ""); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("no hits = %s", w.Body)
	}
}

// ComicVine saying no leaves the match alone and says why.
func TestKeyProblemsAreSaidAndChangeNothing(t *testing.T) {
	for status, want := range map[int]struct {
		code int
		text string
	}{
		401: {502, "didn't accept the API key"},
		420: {429, "used up"},
		500: {502, "Couldn't reach ComicVine"},
	} {
		e := newKeyEnv(t)
		e.post(t, "/review/nc/volume", `{"volume_id":"11"}`, 204)
		e.site.status = status
		body := e.post(t, "/review/nc/volume", `{"volume_id":"12","replace":true}`, want.code)
		if !strings.Contains(body, want.text) {
			t.Errorf("%d: %s", status, body)
		}
		if w := e.do("GET", "/review/search?q=x", ""); w.Code != want.code {
			t.Errorf("%d: search = %d", status, w.Code)
		}
		if m := e.match(t, "nc"); m.Match == nil || m.Match.VolumeID != "11" || e.titles(t) != "Old One|Old Two" {
			t.Errorf("%d: the match changed: %+v", status, m)
		}
		if got := strings.Contains(e.do("GET", "/review", "").Body.String(), `"problem":"key"`); got != (status == 401) {
			t.Errorf("%d: the list says key problem = %v", status, got)
		}
	}
}

func TestReviewGetAndResetUnknownSeries(t *testing.T) {
	for name, e := range map[string]*reviewEnv{"key": newKeyEnv(t).reviewEnv, "data": newReviewEnv(t)} {
		if w := e.do("GET", "/review/nope", ""); w.Code != 404 {
			t.Errorf("%s: get = %d", name, w.Code)
		}
		for _, do := range []string{"volume", "dont-match", "reset"} {
			if w := e.do("POST", "/review/nope/"+do, `{"volume_id":"11"}`); w.Code != 404 {
				t.Errorf("%s: %s = %d %s", name, do, w.Code, w.Body)
			}
		}
	}
}

// With a matching data file.

// addSagaTwo puts a second Saga in the dump, so one can be mistaken for the
// other. It has an issue 1 and no issue 2.
func addSagaTwo(t *testing.T, e *reviewEnv) {
	t.Helper()
	db, err := sql.Open("sqlite3", e.dumpPath)
	must(t, err)
	defer db.Close()
	_, err = db.Exec(`
	INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues) VALUES (70000, 'Saga', '1987', 10, 4);
	INSERT INTO cv_issue(id, volume_id, name, issue_number, cover_date, image_url, description, person_credits, character_credits)
		VALUES (700001, 70000, 'The Other One', '1', '1987-03-14', '', 'd', '[]', '[]');`)
	must(t, err)
}

func (e *reviewEnv) title(t *testing.T, seriesID, issueID string) string {
	t.Helper()
	m, err := e.st.ListIssueEnrichmentForSeries(seriesID)
	must(t, err)
	return m[issueID].Title
}

func TestDataPickReplacesAConfirmedMatch(t *testing.T) {
	e := newReviewEnv(t)
	addSagaTwo(t, e)
	id, issue := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
	e.post(t, "/review/"+id+"/confirm", "", 204)
	if m := e.match(t, id); m.State != matchMatched || m.Match.Year != "2012" || m.Match.CoverURL != sagaCover || e.title(t, id, issue) != "Chapter One" {
		t.Fatalf("confirmed = %+v %+v", m, m.Match)
	}

	e.post(t, "/review/"+id+"/volume", `{"volume_id":"70000"}`, 409)
	// A series that has none of the issues changes nothing.
	e.post(t, "/review/"+id+"/volume", `{"volume_id":"5","replace":true}`, 400)
	if m := e.match(t, id); m.State != matchMatched || m.Match.VolumeID != "49019" || e.title(t, id, issue) != "Chapter One" {
		t.Fatalf("after a pick that didn't take = %+v %+v", m, m.Match)
	}

	e.post(t, "/review/"+id+"/volume", `{"volume_id":"70000","replace":true}`, 204)
	en, err := e.st.GetSeriesEnrichment(id)
	must(t, err)
	if m := e.match(t, id); m.Match.VolumeID != "70000" || en.StartYear != 1987 || e.title(t, id, issue) != "The Other One" {
		t.Errorf("replaced = %+v, year %d, title %q", m.Match, en.StartYear, e.title(t, id, issue))
	}
	// And back, as Undo does.
	e.post(t, "/review/"+id+"/volume", `{"volume_id":"49019","replace":true}`, 204)
	if e.title(t, id, issue) != "Chapter One" {
		t.Errorf("undone title = %q", e.title(t, id, issue))
	}
}

// Picking another series than the guess used to keep the guess's issues.
func TestDataPickOverAGuessBindsItsOwnIssues(t *testing.T) {
	e := newReviewEnv(t)
	addSagaTwo(t, e)
	id, issue := e.seed(t, "Saga", store.MatchStateAmbiguous, "49019", "317966")
	if m := e.match(t, id); m.State != matchUnsure {
		t.Fatalf("state = %s", m.State)
	}
	e.post(t, "/review/"+id+"/volume", `{"volume_id":"70000"}`, 204)
	if got := e.title(t, id, issue); got != "The Other One" {
		t.Errorf("title = %q", got)
	}
}

func TestDataNoMatchThenPickAgain(t *testing.T) {
	e := newReviewEnv(t)
	key := newKeyEnv(t)
	e.a.Vine = enrichment.NewWorker(e.st, key.a.Vine.Client) // a key as well
	id, issue := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
	e.post(t, "/review/"+id+"/confirm", "", 204)

	e.post(t, "/review/"+id+"/dont-match", "", 204)
	if m := e.match(t, id); m.State != matchSkipped || e.title(t, id, issue) != "" || e.list(t).Count != 0 {
		t.Fatalf("no match = %+v, title %q, %d listed", m, e.title(t, id, issue), e.list(t).Count)
	}
	if st, err := e.st.GetEnrichmentState(id); err != nil || st.Status != "skipped" {
		t.Errorf("the worker may still guess at it: %+v %v", st, err)
	}
	e.post(t, "/review/"+id+"/reset", "", 204)
	if e.match(t, id).State != matchUnsure || e.list(t).Count != 1 {
		t.Errorf("reset = %+v, %d listed", e.match(t, id), e.list(t).Count)
	}
	e.post(t, "/review/"+id+"/dont-match", "", 204)
	e.post(t, "/review/"+id+"/volume", `{"volume_id":"49019"}`, 204)
	if m, _ := e.st.GetSeriesMatch(id); m.DontMatch || m.State != store.MatchStateConfirmed || e.title(t, id, issue) != "Chapter One" {
		t.Errorf("picked again = %+v", m)
	}
}

// A series added since the last match run has no row yet.
func TestDataPickForASeriesNotMatchedYet(t *testing.T) {
	e := newReviewEnv(t)
	must(t, e.st.UpsertSeries(store.Series{ID: "saga", Name: "Saga", FolderPath: "/lib/Saga", IssueCount: 1}))
	must(t, e.st.ReplaceIssues("saga", []store.Issue{{ID: "s1", SeriesID: "saga", Filename: "Saga 001.cbz", Number: "1"}}))
	if m := e.match(t, "saga"); m.State != matchWaiting {
		t.Fatalf("state = %s", m.State)
	}
	e.post(t, "/review/saga/volume", `{"volume_id":"49019"}`, 204)
	if e.title(t, "saga", "s1") != "Chapter One" {
		t.Errorf("title = %q", e.title(t, "saga", "s1"))
	}
}

// A file whose hash names one series can still be put in another by hand.
func TestDataPickOutranksAHash(t *testing.T) {
	e := newReviewEnv(t)
	addSagaTwo(t, e)
	id, issue := e.seed(t, "Saga", store.MatchStateNoMatch, "", "")
	s, err := e.st.GetSeries(id)
	must(t, err)
	must(t, os.MkdirAll(s.FolderPath, 0o755))
	f, err := os.Create(filepath.Join(s.FolderPath, "Saga 001.cbz"))
	must(t, err)
	z := zip.NewWriter(f)
	page, err := z.Create("1.jpg")
	must(t, err)
	page.Write([]byte("hashed page")) // the dump knows it as the 2012 one
	z.Close()
	f.Close()

	e.post(t, "/review/"+id+"/volume", `{"volume_id":"70000"}`, 204)
	if got := e.title(t, id, issue); got != "The Other One" {
		t.Errorf("title = %q", got)
	}
}

// everything is a series' match and its issues', without when it was written.
func (e *reviewEnv) everything(t *testing.T, id string) string {
	t.Helper()
	m, err := e.st.GetSeriesMatch(id)
	must(t, err)
	m.UpdatedAt = 0
	ims, err := e.st.ListIssueMatchesForSeries(id)
	must(t, err)
	return fmt.Sprintf("%+v %+v", *m, ims)
}

// Task 343: Undo sends reset. The rejected series used to stay as LCS's guess.
func TestDataUndoAfterAWrongPickBringsTheGuessBack(t *testing.T) {
	for _, state := range []string{store.MatchStateAmbiguous, store.MatchStateHighConfidence} {
		t.Run(state, func(t *testing.T) {
			e := newReviewEnv(t)
			addSagaTwo(t, e)
			id, issue := e.seed(t, "Saga", state, "49019", "317966")
			before := e.everything(t, id)
			for range 2 {
				e.post(t, "/review/"+id+"/volume", `{"volume_id":"70000"}`, 204)
				e.post(t, "/review/"+id+"/reset", "", 204)
				if after := e.everything(t, id); after != before {
					t.Fatalf("after Undo\n%s\nbefore the pick\n%s", after, before)
				}
				if e.match(t, id).State != matchUnsure || e.list(t).Count != 1 || e.title(t, id, issue) != "" {
					t.Errorf("%+v, %d listed, title %q", e.match(t, id), e.list(t).Count, e.title(t, id, issue))
				}
			}
			// A wrong pick, another over it, and then no match at all.
			e.post(t, "/review/"+id+"/volume", `{"volume_id":"70000"}`, 204)
			e.post(t, "/review/"+id+"/volume", `{"volume_id":"49019","replace":true}`, 204)
			e.post(t, "/review/"+id+"/dont-match", "", 204)
			if e.match(t, id).State != matchSkipped {
				t.Errorf("%+v", e.match(t, id))
			}
			e.post(t, "/review/"+id+"/reset", "", 204)
			if after := e.everything(t, id); after != before {
				t.Errorf("after no match and reset\n%s\nbefore\n%s", after, before)
			}
		})
	}
}

func TestDataUndoOfAPickWithoutAGuess(t *testing.T) {
	e := newReviewEnv(t)
	must(t, e.st.UpsertSeries(store.Series{ID: "saga", Name: "Saga", FolderPath: "/lib/Saga", IssueCount: 1}))
	must(t, e.st.ReplaceIssues("saga", []store.Issue{{ID: "s1", SeriesID: "saga", Filename: "Saga 001.cbz", Number: "1"}}))
	e.post(t, "/review/saga/volume", `{"volume_id":"49019"}`, 204)
	e.post(t, "/review/saga/reset", "", 204)
	m, err := e.st.GetSeriesMatch("saga")
	must(t, err)
	ims, err := e.st.ListIssueMatchesForSeries("saga")
	must(t, err)
	if m.VolumeID != "" || m.State != store.MatchStateNoMatch || len(ims) != 0 {
		t.Errorf("%+v %+v", m, ims)
	}
}

// With a key only, the choices are as they were.
func TestKeyUndoBringsTheChoicesBack(t *testing.T) {
	e := newKeyEnv(t)
	before := `[{"volume_id":12,"name":"Night Courier"},{"volume_id":11,"name":"Night Courier"}]`
	_, err := e.st.EnqueueMissingEnrichment()
	must(t, err)
	must(t, e.st.SetEnrichmentCandidates("nc", before))
	e.post(t, "/review/nc/volume", `{"source":"comicvine","volume_id":"11"}`, 204)
	e.post(t, "/review/nc/reset", "", 204)
	st, err := e.st.GetEnrichmentState("nc")
	must(t, err)
	if st.Status != "pending_review" || st.ChosenVolumeID != 0 || st.Candidates != before || e.titles(t) != "|" {
		t.Errorf("%+v, titles %q", st, e.titles(t))
	}
}

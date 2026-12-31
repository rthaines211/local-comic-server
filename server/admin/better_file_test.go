package admin

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/match"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/store"
)

// Task 388.
func TestKeyPickWithoutAnyOfTheIssuesIsRefused(t *testing.T) {
	e := newKeyEnv(t)
	must(t, e.st.ReplaceIssues("nc", []store.Issue{{ID: "nc-40", SeriesID: "nc", Filename: "Night Courier 040.cbz", Number: "40"}}))
	body := e.post(t, "/review/nc/volume", `{"volume_id":"11","replace":true}`, 400)
	if !strings.Contains(body, ErrNoVolume.Error()) {
		t.Errorf("said %s", body)
	}
	if m := e.match(t, "nc"); m.State == "matched" {
		t.Errorf("%+v", m)
	}
	if _, err := e.st.GetSeriesEnrichment("nc"); err == nil {
		t.Error("details were saved")
	}
}

// old makes the series look synced, and says whether a device gets it again.
func (e *reviewEnv) old(t *testing.T, id string) (sent func() bool) {
	t.Helper()
	_, err := e.st.DB().Exec(`UPDATE series SET updated_at = '2001-01-01 00:00:00' WHERE id = ?`, id)
	must(t, err)
	return func() bool {
		s, err := e.st.GetSeries(id)
		must(t, err)
		return s.UpdatedAt.Year() > 2001
	}
}

// Task 394.
func TestMatchesMadeOnTheServersPageReachDevices(t *testing.T) {
	e := newReviewEnv(t)
	id, issue := e.seed(t, "Saga (2012)", store.MatchStateHighConfidence, "49019", "317966")
	do := func(what, path, body string) {
		t.Helper()
		sent := e.old(t, id)
		e.post(t, path, body, 204)
		if !sent() {
			t.Errorf("%s: a device doesn't hear of it", what)
		}
	}
	sent := e.old(t, id)
	if w := e.do("POST", "/admin/match/confirm-all", ""); w.Code/100 != 2 || !sent() {
		t.Errorf("confirm all: %d %s", w.Code, w.Body)
	}
	do("unconfirm", "/admin/match/"+id+"/unconfirm", "")
	do("one issue", "/admin/match/"+id+"/repin", `{"issue_id":"`+issue+`","upstream_id":"317966"}`)
	do("the volume", "/admin/match/"+id+"/volume", `{"source":"comicvine","volume_id":"49019"}`)
}

// Task 395: X-Men (2019) was guessed to be the series of 1991.
func TestPickingAnotherVolumeTiesTheIssuesAnew(t *testing.T) {
	e := newReviewEnv(t)
	db, err := sql.Open("sqlite3", e.dumpPath)
	must(t, err)
	_, err = db.Exec(`
	INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues) VALUES (4605, 'X-Men', '1991', 10, 275), (122302, 'X-Men', '2019', 10, 21);
	INSERT INTO cv_issue(id, volume_id, name, issue_number, cover_date, image_url, description, person_credits, character_credits)
		VALUES (911, 4605, 'Rubicon', '1', '1991-10-01', '', 'd', '[]', '[]'), (191, 122302, 'Pax Krakoa', '1', '2019-12-01', '', 'd', '[]', '[]')`)
	must(t, err)
	must(t, db.Close())
	id, issue := e.seed(t, "X-Men", store.MatchStateHighConfidence, "4605", "911")
	e.post(t, "/admin/match/"+id+"/volume", `{"source":"comicvine","volume_id":"122302"}`, 204)
	must(t, e.a.confirm(id))
	if got := e.title(t, id, issue); got != "Pax Krakoa" {
		t.Errorf("title %q", got)
	}
}

// Task 396: typing the name is enough.
func TestATypedNameIsMatchedByItself(t *testing.T) {
	a, st, lib := pipeAdmin(t, nil)
	a.Events, a.DataFile = NewEventHub(), DataFile{Path: "/d.db", stamp: "one"}
	pipeCBZ(t, filepath.Join(lib, "stuff", "001.cbz"), []byte("x"))
	id := addSeries(t, st, lib, "stuff", map[string]string{"001.cbz": "1"})
	a.StartKeepMatched(func() bool { return false })
	state := func(want string) {
		t.Helper()
		var m *store.SeriesMatch
		for range 200 {
			if m, _ = st.GetSeriesMatch(id); m != nil && m.VolumeID == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%+v, want %q", m, want)
	}
	state("")
	name := "Saga (2012)"
	must(t, st.UpdateSeriesMetadata(id, store.SeriesMetadataPatch{Name: &name}))
	a.MatchAgain(id)
	state("49019")
}

// Task 398.
func TestAReplacedDataFileIsTakenUp(t *testing.T) {
	e := newReviewEnv(t)
	cv, err := localcv.Open(e.dumpPath)
	must(t, err)
	t.Cleanup(func() { cv.Close() })
	e.a.Match, e.a.DataFile = match.NewRunner(e.st, cv, nil, nil), DataFileFrom(e.dumpPath, nil)
	kicked := 0
	e.a.keepKick = func() { kicked++ }
	w := dataWatch{a: e.a, open: DataOpener{Reopen: cv.Reopen}}
	if hits := e.search(t, "Paper Moons", ""); len(hits) != 0 {
		t.Fatalf("%+v", hits)
	}
	w.look()

	_, newer := reviewCV(t)
	db, err := sql.Open("sqlite3", newer)
	must(t, err)
	_, err = db.Exec(`INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues) VALUES (81, 'Paper Moons', '2026', 10, 3)`)
	must(t, err)
	must(t, db.Close())
	must(t, os.Rename(newer, e.dumpPath))
	must(t, os.Chtimes(e.dumpPath, time.Now(), time.Now().Add(time.Minute)))
	w.look() // it may still be being copied
	if kicked != 0 {
		t.Error("taken up at the first look")
	}
	w.look()
	if hits := e.search(t, "Paper Moons", ""); len(hits) != 1 || kicked != 1 {
		t.Errorf("%+v, matched again %d times", hits, kicked)
	}

	// Its drive goes, and comes back.
	away := e.dumpPath + ".away"
	must(t, os.Rename(e.dumpPath, away))
	w.look()
	if b := e.do("GET", "/admin/match/data", "").Body.String(); !strings.Contains(b, `"missing"`) || strings.Contains(b, "restart") {
		t.Error(b)
	}
	must(t, os.Rename(away, e.dumpPath))
	w.look()
	w.look()
	if b := e.do("GET", "/admin/match/data", "").Body.String(); strings.Contains(b, "problem") || kicked != 2 {
		t.Errorf("%s, matched again %d times", b, kicked)
	}

	// Something else is put there: it is said, and what was open still works.
	must(t, os.Remove(e.dumpPath))
	must(t, os.WriteFile(e.dumpPath, []byte("not data at all, just words that go on for a while"), 0o644))
	w.look()
	w.look()
	if b := e.do("GET", "/admin/match/data", "").Body.String(); !strings.Contains(b, `"not_data"`) {
		t.Error(b)
	}
	if hits := e.search(t, "Paper Moons", ""); len(hits) != 1 {
		t.Errorf("%+v", hits)
	}
}

func TestADataFileThatWasAwayAtTheStart(t *testing.T) {
	e := newReviewEnv(t)
	away := e.dumpPath + ".away"
	must(t, os.Rename(e.dumpPath, away))
	_, err := localcv.Open(e.dumpPath)
	e.a.Match, e.a.DataFile = nil, DataFileFrom(e.dumpPath, err)
	w := dataWatch{a: e.a, open: DataOpener{Open: func() (*match.Runner, error) {
		cv, err := localcv.Open(e.dumpPath)
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { cv.Close() })
		return match.NewRunner(e.st, cv, nil, nil), nil
	}}}
	w.look()
	if r := e.do("GET", "/review", ""); r.Code != 412 {
		t.Errorf("away: %d", r.Code)
	}
	must(t, os.Rename(away, e.dumpPath))
	w.look()
	w.look()
	if hits := e.search(t, "Saga", ""); len(hits) != 1 || !e.a.MatchesFromFile() {
		t.Errorf("%+v", hits)
	}
}

// Task 399.
func TestAKeyAndADataFileTellOneStory(t *testing.T) {
	e := newReviewEnv(t)
	site := &testvine.Site{}
	add := func(name string, year int) string {
		v := site.Add(name, year, 3, "Image")
		site.AddIssues(v, 3)
		return name
	}
	fresh := add("Newer Than The File", 2026)
	add("Saga", 1987) // the file guesses the one of 2012
	w := enrichment.NewWorker(e.st, site.Client(t))
	e.a.Vine = w
	e.a.ShareMatches(w)
	online, _ := e.seed(t, fresh+" (2026)", store.MatchStateNoMatch, "", "")
	other, _ := e.seed(t, "Saga (1987)", store.MatchStateAmbiguous, "49019", "317966")
	none, _ := e.seed(t, "Newer Than The File (2026) no", store.MatchStateNoMatch, "", "")
	must(t, e.st.SetDontMatch(none, true))
	_, err := e.st.EnqueueMissingEnrichment()
	must(t, err)
	w.Start()
	t.Cleanup(w.Stop)
	for i := 0; i < 300 && e.match(t, online).State != "matched"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	m := e.match(t, online)
	if m.State != "matched" || m.Match == nil || m.Match.Name != fresh || !m.Auto {
		t.Errorf("the panel: %+v", m)
	}
	if en, err := e.st.GetSeriesEnrichment(online); err != nil || en.VolumeName != fresh {
		t.Errorf("the series' page: %+v %v", en, err)
	}
	for range 300 {
		if st, err := e.st.GetEnrichmentState(other); err == nil && st.Status != "queued" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, it := range e.list(t).Items {
		if it["series_id"] == online || it["series_id"] == none {
			t.Errorf("still in the Inbox: %v", it)
		}
	}
	// The two disagree, so a person is asked and no details show meanwhile.
	if en, err := e.st.GetSeriesEnrichment(other); err == nil {
		t.Errorf("details of %q beside a guess of another", en.VolumeName)
	}
	if m := e.match(t, other); m.State != "unsure" {
		t.Errorf("%+v", m)
	}
	if m := e.match(t, none); m.State != "skipped" {
		t.Errorf("%+v", m)
	}
}

// Task 415, as the app asks.
func TestSagaTwentyTwelveIsFirst(t *testing.T) {
	e := newReviewEnv(t)
	db, err := sql.Open("sqlite3", e.dumpPath)
	must(t, err)
	_, err = db.Exec(`INSERT INTO cv_publisher(id, name) VALUES (11, 'Dark Horse');
	INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues) VALUES (1, 'Saga', '2013', 11, 72), (2, 'Saga', '1985', 11, 9),
		(3, 'Clone Saga', '2012', 11, 100), (4, 'Saga 2012 Annual', '2024', 11, 1)`)
	must(t, err)
	must(t, db.Close())
	id, _ := e.seed(t, "Saga", store.MatchStateNoMatch, "", "")
	for _, more := range []string{"", "&series=" + id} {
		for q, want := range map[string]string{"Saga 2012": "49019", "saga (2012)": "49019", "Saga 1985": "2", "Saga Dark Horse 2013": "1", "image saga": "49019"} {
			hits := e.search(t, q, more)
			if len(hits) == 0 || hits[0].VolumeID != want || !hits[0].Likely {
				t.Errorf("%s%s: %+v", q, more, hits)
			}
		}
	}
}

func TestTheServersPageAsksTheDataFileToo(t *testing.T) {
	a, st, lib := pipeAdmin(t, nil)
	id := addSeries(t, st, lib, "Saga", map[string]string{"001.cbz": "1"})
	r := httptest.NewRequest(http.MethodGet, "/?q=Saga+2012", nil)
	hits, _, err := a.dataSearch(r.URL.Query().Get("q"), nil)
	if err != nil || len(hits) != 1 {
		t.Errorf("%s: %+v %v", id, hits, err)
	}
	must(t, a.keepMatched(context.Background()))
}

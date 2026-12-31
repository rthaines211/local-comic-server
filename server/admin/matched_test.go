package admin

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/store"
)

func (e *reviewEnv) search(t *testing.T, q, more string) []VolumeHit {
	t.Helper()
	w := e.do("GET", "/review/search?q="+url.QueryEscape(q)+more, "")
	var hits []VolumeHit
	if err := json.Unmarshal(w.Body.Bytes(), &hits); w.Code != 200 || err != nil {
		t.Fatalf("search %q = %d: %s", q, w.Code, w.Body)
	}
	return hits
}

func (e *reviewEnv) matched(t *testing.T) []MatchedItem {
	t.Helper()
	w := e.do("GET", "/review/matched", "")
	var l struct{ Items []MatchedItem }
	if err := json.Unmarshal(w.Body.Bytes(), &l); w.Code != 200 || err != nil {
		t.Fatalf("matched = %d: %s", w.Code, w.Body)
	}
	return l.Items
}

// Task 347.
func TestAPastedAddressFindsJustThatSeries(t *testing.T) {
	e := newKeyEnv(t)
	for _, q := range []string{"https://comicvine.gamespot.com/night-courier/4050-11/", "4050-11"} {
		hits := e.search(t, q, "&series=nc")
		if len(hits) != 1 || hits[0].VolumeID != "11" || !hits[0].Likely || hits[0].URL != "https://comicvine.gamespot.com/volume/4050-11/" {
			t.Errorf("%s: %+v", q, hits)
		}
	}
	if hits := e.search(t, "https://comicvine.gamespot.com/nothing/4050-999/", ""); len(hits) != 0 {
		t.Errorf("no such page: %+v", hits)
	}
	e.site.status = 500
	if w := e.do("GET", "/review/search?q=4050-12", ""); w.Code != 502 {
		t.Errorf("ComicVine down: %d", w.Code)
	}
}

func TestAPastedAddressWithADataFile(t *testing.T) {
	e := newReviewEnv(t)
	for _, q := range []string{"https://comicvine.gamespot.com/saga/4050-49019/", "https://comicvine.gamespot.com/saga-1/4000-317966/"} {
		if hits := e.search(t, q, ""); len(hits) != 1 || hits[0].Name != "Saga" || hits[0].Online {
			t.Errorf("%s: %+v", q, hits)
		}
	}
	if hits := e.search(t, "4050-3", ""); len(hits) != 0 {
		t.Errorf("not in the file, and no key: %+v", hits)
	}
	site := &testvine.Site{}
	site.AddIssues(site.Add("Saga of Tomorrow", 2026, 3, "Image"), 3)
	e.a.Vine = enrichment.NewWorker(e.st, site.Client(t))
	for _, q := range []string{"4050-1", "https://comicvine.gamespot.com/x/4000-1002/"} {
		if hits := e.search(t, q, ""); len(hits) != 1 || hits[0].Name != "Saga of Tomorrow" || !hits[0].Online {
			t.Errorf("%s: %+v", q, hits)
		}
	}
}

// Task 349, with a key alone.
func TestMatchedByItselfIsListed(t *testing.T) {
	e := newKeyEnv(t)
	if l := e.matched(t); len(l) != 0 {
		t.Fatalf("before: %+v", l)
	}
	e.a.Vine.Start()
	t.Cleanup(e.a.Vine.Stop)
	_, err := e.st.EnqueueMissingEnrichment()
	must(t, err)
	e.a.Vine.Kick()
	for i := 0; i < 100 && len(e.matched(t)) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	l := e.matched(t)
	if len(l) != 1 || l[0].Name != "Night Courier (2019)" || l[0].Year != 2019 || l[0].IssueCount != 2 || l[0].At == 0 ||
		l[0].LocalCoverURL != "/library/nc/cover" || l[0].Match.Year != "2019" || l[0].Match.CoverURL != "https://img/12.jpg" {
		t.Fatalf("listed: %+v", l)
	}
	asked := len(e.site.asked)
	e.matched(t)
	if len(e.site.asked) != asked {
		t.Error("the list asked ComicVine")
	}
	// What a person chose isn't LCS's.
	e.post(t, "/review/nc/volume", `{"volume_id":"11","replace":true}`, 204)
	if l := e.matched(t); len(l) != 0 {
		t.Errorf("after a change: %+v", l)
	}
}

func TestMatchedByItselfWithADataFile(t *testing.T) {
	e := newReviewEnv(t)
	id, _ := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
	must(t, e.a.confirmBy(id, "pipeline"))
	mine, _ := e.seed(t, "Mine", store.MatchStateHighConfidence, "49019", "317967")
	must(t, e.a.confirm(mine))
	l := e.matched(t)
	if len(l) != 1 || l[0].SeriesID != id || l[0].Match.Name != "Saga" || l[0].Match.CoverURL != sagaCover {
		t.Errorf("%+v", l)
	}
}

// Task 364.
func TestAnnualsInsideAnotherSeriesSaySo(t *testing.T) {
	e := newReviewEnv(t)
	parent, _ := e.seed(t, "Saga", store.MatchStateNoMatch, "", "")
	annual, _ := e.seed(t, "Saga Annual", store.MatchStateNoMatch, "", "")
	_, err := e.st.SetAutoAnnualLinks([]store.AnnualLink{{AnnualID: annual, ParentID: parent}})
	must(t, err)
	for _, it := range e.list(t).Items {
		in := it["series_id"] == annual
		if in != (it["parent_id"] == parent) || in != (it["parent_name"] == "Saga") {
			t.Errorf("%+v", it)
		}
	}
}

// Task 367, with a matching data file.
func TestADataFileKnowsOtherNames(t *testing.T) {
	e := newReviewEnv(t)
	db, err := sql.Open("sqlite3", e.dumpPath)
	must(t, err)
	_, err = db.Exec(`UPDATE cv_volume SET aliases = 'La Saga' || char(10) || 'Saga Deluxe' WHERE id = 49019`)
	must(t, err)
	must(t, db.Close())
	id, _ := e.seed(t, "La Saga (2012)", store.MatchStateNoMatch, "", "")
	if hits := e.search(t, "La Saga", "&series="+id); len(hits) != 1 || hits[0].VolumeID != "49019" || hits[0].AlsoNamed != "La Saga" {
		t.Fatalf("search: %+v", hits)
	}
	s, err := e.st.GetSeries(id)
	must(t, err)
	if _, _, err := e.a.Match.MatchSeries(t.Context(), *s); err != nil {
		t.Fatal(err)
	}
	it := e.list(t).Items[0]
	if it["guess_volume_id"] != "49019" || it["guess_also_named"] != "La Saga" || it["state"] != store.MatchStateHighConfidence || it["likely"] == true {
		t.Errorf("guess: %+v", it)
	}
	// One that is really called that, of another year, leaves it to a person.
	db, err = sql.Open("sqlite3", e.dumpPath)
	must(t, err)
	_, err = db.Exec(`INSERT INTO cv_volume(id, name, start_year, count_of_issues) VALUES (5, 'La Saga', '1990', 9)`)
	must(t, err)
	must(t, db.Close())
	e2, _ := e.seed(t, "La Saga (2012)", store.MatchStateNoMatch, "", "")
	if _, err := e.a.Match.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m, _ := e.st.GetSeriesMatch(e2); m.VolumeID != "" {
		t.Errorf("matched all the same: %+v", m)
	}
}

// Task 369: ComicVine knows what came out after the file was made.
func TestOnlineResultsBesideADataFile(t *testing.T) {
	e := newReviewEnv(t)
	id, issue := e.seed(t, "Saga (2026)", store.MatchStateAmbiguous, "49019", "317966")
	if hits := e.search(t, "Saga", "&online=only&series="+id); len(hits) != 0 {
		t.Fatalf("without a key: %+v", hits)
	}
	site := &testvine.Site{}
	site.AddIssues(site.Add("Saga", 2026, 3, "Image"), 3)
	e.a.Vine = enrichment.NewWorker(e.st, site.Client(t))
	if hits := e.search(t, "Saga", "&series="+id); len(hits) != 1 || hits[0].Online || site.Asked != nil {
		t.Errorf("the file's own: %+v, asked %v", hits, site.Asked)
	}
	hits := e.search(t, "Saga", "&online=only&series="+id)
	if len(hits) != 1 || !hits[0].Online || hits[0].Likely || hits[0].Year != "2026" {
		t.Fatalf("online: %+v", hits)
	}

	before := e.everything(t, id)
	site.Down = true
	e.post(t, "/review/"+id+"/volume", `{"volume_id":"1"}`, 502)
	if e.everything(t, id) != before {
		t.Error("a pick without an answer changed something")
	}
	site.Down = false
	e.post(t, "/review/"+id+"/volume", `{"volume_id":"1"}`, 204)
	m := e.match(t, id)
	if m.State != matchMatched || m.Auto || m.Match.VolumeID != "1" || m.Match.Year != "2026" || e.title(t, id, issue) != "Part 1" || e.list(t).Count != 0 {
		t.Fatalf("picked: %+v %+v, title %q", m, m.Match, e.title(t, id, issue))
	}

	// The next issue gets its details from ComicVine too.
	must(t, e.st.ReplaceIssues(id, []store.Issue{{ID: issue, SeriesID: id, Filename: "Saga 001.cbz", Number: "1"}, {ID: "two", SeriesID: id, Filename: "Saga 002.cbz", Number: "2", Position: 1}}))
	must(t, e.st.RefreshSoon(id))
	if r, err := e.st.NextMatchRefresh(time.Now()); err != nil || r == nil || r.SeriesID != id {
		t.Errorf("not looked up again: %+v %v", r, err)
	}

	e.post(t, "/review/"+id+"/reset", "", 204)
	if m := e.match(t, id); m.State != matchUnsure || e.title(t, id, issue) != "" {
		t.Errorf("undone: %+v", m)
	}
	if g := e.list(t).Items; len(g) != 1 || g[0]["guess_volume_id"] != "49019" {
		t.Errorf("the guess isn't back: %+v", g)
	}
}

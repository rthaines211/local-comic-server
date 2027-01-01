package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func (e *reviewEnv) changes(t *testing.T) []changeItem {
	t.Helper()
	w := e.do("GET", "/changes", "")
	var l struct{ Items []changeItem }
	if err := json.Unmarshal(w.Body.Bytes(), &l); w.Code != 200 || err != nil {
		t.Fatalf("changes = %d: %s", w.Code, w.Body)
	}
	return l.Items
}

func (e *reviewEnv) undo(t *testing.T, id int64, want int) {
	t.Helper()
	e.post(t, fmt.Sprintf("/changes/%d/undo", id), "", want)
}

func str(s string) *string { return &s }

// say is a change in short.
func say(c changeItem) string {
	is := func(m *matchState) string {
		if m == nil || m.Match == nil {
			return m.State
		}
		return m.State + " " + m.Match.VolumeID + " " + m.Match.Year
	}
	return is(c.Was) + " > " + is(c.Now)
}

// Task 409, with a key alone.
func TestEachChangeOfAMatchCanBeTakenBack(t *testing.T) {
	e := newKeyEnv(t)
	must(t, e.st.SetEnrichmentState("nc", "pending_review", 0))
	must(t, e.st.SetEnrichmentCandidates("nc", `[{"volume_id":12,"name":"Night Courier","start_year":2019}]`))
	e.post(t, "/review/nc/volume", `{"volume_id":"11"}`, 204)
	must(t, e.st.UpdateIssueMetadata("nc-1", store.IssueMetadataPatch{Title: str("Mine")}))
	e.post(t, "/review/nc/volume", `{"volume_id":"12","replace":true}`, 204)
	e.post(t, "/review/nc/dont-match", "", 204)

	l := e.changes(t)
	var got []string
	for _, c := range l {
		got = append(got, say(c))
	}
	if strings.Join(got, "; ") != "matched 12 2019 > skipped; matched 11 1988 > matched 12 2019; open > matched 11 1988" {
		t.Fatalf("changes = %q", got)
	}
	if !l[0].CanUndo || l[1].CanUndo || l[2].CanUndo || l[0].Name != "Night Courier (2019)" || l[0].At == 0 || l[0].ByLCS {
		t.Errorf("%+v", l)
	}
	e.undo(t, l[2].ID, 409)
	e.undo(t, 999, 404)

	asked := e.site.quiet()
	e.undo(t, l[0].ID, 200)
	if m := e.match(t, "nc"); m.State != matchMatched || m.Match.VolumeID != "12" || m.Match.Publisher != "New Press" {
		t.Fatalf("no match taken back: %+v", m)
	}
	if e.titles(t) != "Mine|" {
		t.Errorf("titles = %s", e.titles(t))
	}
	e.undo(t, l[1].ID, 200)
	if m := e.match(t, "nc"); m.State != matchMatched || m.Match.VolumeID != "11" {
		t.Fatalf("the first match is back: %+v", m)
	}
	if e.titles(t) != "Mine|Old Two" {
		t.Errorf("titles = %s", e.titles(t))
	}
	if en, err := e.st.GetSeriesEnrichment("nc"); err != nil || !strings.Contains(en.Creators, "Ada Old") || strings.Contains(en.Creators, "Ben New") {
		t.Errorf("people: %+v %v", en, err)
	}
	e.undo(t, l[2].ID, 200)
	if m := e.match(t, "nc"); m.State != matchUnsure || e.titles(t) != "Mine|" || e.list(t).Count != 1 {
		t.Errorf("back in the Inbox: %+v, %s", m, e.titles(t))
	}
	if len(e.site.asked()) != asked {
		t.Errorf("undoing asked ComicVine: %q", e.site.asked()[asked:])
	}
	for _, c := range e.changes(t) {
		if !c.Undone || c.CanUndo {
			t.Errorf("not marked: %+v", c)
		}
	}
	e.undo(t, l[0].ID, 409)
	e.untouched(t)
}

func TestWhatWasTypedLaterOutlivesAnUndo(t *testing.T) {
	e := newKeyEnv(t)
	e.post(t, "/review/nc/volume", `{"volume_id":"11"}`, 204)
	e.post(t, "/review/nc/volume", `{"volume_id":"12","replace":true}`, 204)
	must(t, e.st.UpdateSeriesMetadata("nc", store.SeriesMetadataPatch{Publisher: str("Mine"), Writer: str("Me"), Description: str("About it")}))
	must(t, e.st.UpdateIssueMetadata("nc-2", store.IssueMetadataPatch{Title: str("Typed"), CoverDate: str("1990-05")}))
	e.undo(t, e.changes(t)[0].ID, 200)
	en, err := e.st.GetSeriesEnrichment("nc")
	must(t, err)
	if en.VolumeID != 11 || en.Publisher != "Mine" || en.Description != "About it" || !strings.Contains(en.Creators, `"Me"`) || strings.Contains(en.Creators, "Ada") {
		t.Errorf("%+v", en)
	}
	if e.titles(t) != "Old One|Typed" {
		t.Errorf("titles = %s", e.titles(t))
	}
	if d, err := e.st.ListIssueDetails("nc"); err != nil || d["nc-2"].CoverDate != "1990-05" || d["nc-1"].CoverDate != "1988-01-01" {
		t.Errorf("dates: %+v %v", d, err)
	}
}

func TestChangesWithADataFile(t *testing.T) {
	e := newReviewEnv(t)
	id, issue := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
	e.post(t, "/review/"+id+"/confirm", "", 204)
	auto, _ := e.seed(t, "Other", store.MatchStateHighConfidence, "49019", "317967")
	must(t, e.st.NoteMatch(auto, true, true, func() error { return e.a.confirmBy(auto, "pipeline") }))
	e.post(t, "/review/"+id+"/dont-match", "", 204)
	l := e.changes(t)
	if len(l) != 3 || say(l[0]) != "matched 49019 2012 > skipped" || !l[1].ByLCS || say(l[2]) != "open > matched 49019 2012" || l[0].Now.Match != nil || l[0].Was.Match.Name != "Saga" {
		t.Fatalf("%+v", l)
	}
	e.undo(t, l[0].ID, 200)
	if m := e.match(t, id); m.State != matchMatched || m.Match.VolumeID != "49019" {
		t.Fatalf("%+v", m)
	}
	if ie, err := e.st.GetIssueEnrichment(issue); err != nil || ie.VineID != 317966 {
		t.Errorf("the comic's details: %+v %v", ie, err)
	}
	e.undo(t, l[2].ID, 200)
	e.undo(t, l[1].ID, 200)
	if n := e.list(t).Count; n != 2 {
		t.Errorf("%d in the Inbox, want both", n)
	}
	// Every other change keeps being possible after it.
	e.post(t, "/review/"+id+"/confirm", "", 204)
}

func TestOnlyTheLastChangesAreKept(t *testing.T) {
	e := newReviewEnv(t)
	id, _ := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
	mine, _ := e.seed(t, "Mine", store.MatchStateHighConfidence, "49019", "317967")
	e.post(t, "/review/"+mine+"/confirm", "", 204)
	for i := 0; i < 60; i++ {
		is := i%2 == 0
		must(t, e.st.NoteMatch(id, true, true, func() error { return e.st.SetDontMatch(id, is) }))
	}
	l := e.changes(t)
	if len(l) != 51 || l[50].SeriesID != mine {
		t.Errorf("%d changes, want LCS's last 50 and the person's", len(l))
	}
	must(t, e.st.SetSeriesHidden([]string{id}, true))
	if l := e.changes(t); len(l) != 1 {
		t.Errorf("a hidden series is listed: %d", len(l))
	}
}

// Task 408.
func TestSetAsideSeriesAreListedAndComeBack(t *testing.T) {
	key, data := newKeyEnv(t).reviewEnv, newReviewEnv(t)
	id, _ := data.seed(t, "Saga", store.MatchStateNoMatch, "", "")
	for _, c := range []struct {
		e  *reviewEnv
		id string
	}{{key, "nc"}, {data, id}} {
		aside := func() (n int, items []SetAsideItem) {
			t.Helper()
			var list struct {
				SetAside int `json:"set_aside"`
			}
			must(t, json.Unmarshal(c.e.do("GET", "/review", "").Body.Bytes(), &list))
			var l struct{ Items []SetAsideItem }
			must(t, json.Unmarshal(c.e.do("GET", "/review/set-aside", "").Body.Bytes(), &l))
			return list.SetAside, l.Items
		}
		if n, l := aside(); n != 0 || len(l) != 0 {
			t.Errorf("before: %d %+v", n, l)
		}
		c.e.post(t, "/review/"+c.id+"/dont-match", "", 204)
		if n, l := aside(); n != 1 || len(l) != 1 || l[0].SeriesID != c.id || l[0].Name == "" || l[0].IssueCount == 0 {
			t.Errorf("set aside: %d %+v", n, l)
		}
		c.e.post(t, "/review/"+c.id+"/reset", "", 204)
		if n, _ := aside(); n != 0 || c.e.list(t).Count != 1 {
			t.Errorf("%s didn't come back", c.id)
		}
	}
}

// Task 380.
func TestUnconfirmOnTheWebPageKeepsWhatWasTyped(t *testing.T) {
	e := newReviewEnv(t)
	id, issue := e.seed(t, "Saga", store.MatchStateHighConfidence, "49019", "317966")
	e.post(t, "/review/"+id+"/confirm", "", 204)
	must(t, e.st.UpdateSeriesMetadata(id, store.SeriesMetadataPatch{Description: str("My words")}))
	must(t, e.st.UpdateIssueMetadata(issue, store.IssueMetadataPatch{Title: str("My title"), Summary: str("My summary")}))
	r := e.form(t, "/_admin/match/unconfirm", url.Values{"series_id": {id}})
	if r != http.StatusSeeOther {
		t.Fatalf("unconfirm = %d", r)
	}
	se, err := e.st.GetSeriesEnrichment(id)
	must(t, err)
	ie, err := e.st.GetIssueEnrichment(issue)
	must(t, err)
	if se.VolumeID != 0 || ie.VineID != 0 || se.Description != "My words" || ie.Title != "My title" || ie.Summary != "My summary" {
		t.Errorf("%+v\n%+v", se, ie)
	}
}

func (e *reviewEnv) form(t *testing.T, path string, v url.Values) int {
	t.Helper()
	mux := http.NewServeMux()
	e.a.Register(mux)
	e.mux = mux
	return e.do("POST", path+"?"+v.Encode(), "").Code
}

// Task 407.
func TestMatchingIsCounted(t *testing.T) {
	e := newReviewEnv(t)
	now := func() string { return strings.TrimSpace(e.do("GET", "/review/matching", "").Body.String()) }
	if now() != "{}" {
		t.Errorf("idle: %s", now())
	}
	step := e.a.countMatching(map[string]bool{"a": true, "b": true, "c": true})
	step("x") // one that isn't to be done
	for _, id := range []string{"a", "b", "b"} {
		step(id)
	}
	if now() != `{"matching":{"done":1,"total":3}}` {
		t.Errorf("the second of three: %s", now())
	}
	if w := e.do("GET", "/review", ""); !strings.Contains(w.Body.String(), `"matching":{"done":1,"total":3}`) {
		t.Errorf("the Inbox: %s", w.Body)
	}
}

package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/store"
)

// Task 404.
func TestSeveralSeriesGetOneDetailAndGiveItBack(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 30; i++ {
		for n := 1; n < 3; n++ {
			tagged(t, root, fmt.Sprintf("Series %c%d/Series %c%d %03d.cbz", 'A'+i%26, i, 'A'+i%26, i, n), "<Publisher>Image</Publisher><Genre>Noir</Genre><Penciller>P</Penciller>")
		}
	}
	srv := newTestServer(t)
	mustScan(t, srv, root)
	srv.Admin = nil
	all, err := srv.Store.ListSeries()
	if err != nil || len(all) != 30 {
		t.Fatalf("%d series, %v", len(all), err)
	}
	var ids []string
	before := map[string]SeriesDetailResponse{}
	for i, s := range all {
		ids = append(ids, s.ID)
		if i == 0 { // typed before
			call(t, srv, "PATCH", "/series/"+s.ID+"/metadata", `{"publisher":"Me","writer":"Ann"}`, nil)
		}
		before[s.ID] = detail(t, srv, s.ID)
	}
	files := treeOf(t, root)
	list, _ := json.Marshal(ids)
	var out struct {
		Change int64
		Done   []string
	}
	if code := call(t, srv, "POST", "/series/metadata", `{"series_ids":`+string(list)+`,"publisher":"DC Comics","writer":"Bo, Cy","genres":["Odd","War"]}`, &out); code != 200 || len(out.Done) != 30 {
		t.Fatalf("%d %+v", code, out)
	}
	for _, id := range ids {
		d := detail(t, srv, id)
		if d.Publisher != "DC Comics" || d.Writer != "Bo, Cy" || !reflect.DeepEqual(d.Genres, []string{"Odd", "War"}) || d.Penciller != before[id].Penciller {
			t.Fatalf("%s: %+v", id, d)
		}
	}
	// One is changed again by hand, which the undo leaves.
	call(t, srv, "PATCH", "/series/"+ids[3]+"/metadata", `{"publisher":"Later"}`, nil)
	typed := detailsOf(t, srv, ids[0]).Typed
	if !reflect.DeepEqual(typed, []string{"publisher", "writer", "genres"}) {
		t.Errorf("typed %q", typed)
	}
	if _, err := srv.Store.UndoChange(out.Change, false, false); err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		d, was := detail(t, srv, id), before[id]
		if i == 3 {
			was.Publisher, was.EnrichmentStatus = "Later", "manual"
		}
		if !reflect.DeepEqual(d, was) {
			t.Errorf("%d not as it was:\n%+v\n%+v", i, d, was)
		}
		want := map[int][]string{0: {"publisher", "writer"}, 3: {"publisher"}}[i]
		if got := detailsOf(t, srv, id).Typed; len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("%d: typed %q, want %q", i, got, want)
		}
	}
	if now := treeOf(t, root); !reflect.DeepEqual(now, files) {
		t.Error("a comic file changed")
	}
	for body, want := range map[string]int{
		`{"series_ids":[],"publisher":"x"}`: 400, `{"series_ids":["a"]}`: 400, `{"series_ids":["gone"],"publisher":"x"}`: 404,
	} {
		if code := call(t, srv, "POST", "/series/metadata", body, nil); code != want {
			t.Errorf("%s = %d, want %d", body, code, want)
		}
	}
}

func TestSeveralMatchedSeriesGetTheMatchsDetailsBack(t *testing.T) {
	site := &testvine.Site{}
	saga := site.Add("Saga", 2012, 66, "Image")
	site.AddIssues(saga, 66)
	root := t.TempDir()
	for n := 1; n < 4; n++ {
		tagged(t, root, fmt.Sprintf("Saga (2012)/Saga %03d.cbz", n), "")
	}
	srv := withVine(t, site)
	mustScan(t, srv, root)
	srv.Enrichment.Kick()
	id, _ := matchedTo(t, srv)
	before := detail(t, srv, id)
	var out struct{ Change int64 }
	call(t, srv, "POST", "/series/metadata", `{"series_ids":["`+id+`"],"publisher":"Mine","writer":"Me"}`, &out)
	if d := detail(t, srv, id); d.Publisher != "Mine" || d.Writer != "Me" {
		t.Fatalf("%+v", d)
	}
	if _, err := srv.Store.UndoChange(out.Change, false, false); err != nil {
		t.Fatal(err)
	}
	if d := detail(t, srv, id); !reflect.DeepEqual(d, before) {
		t.Errorf("not as it was:\n%+v\n%+v", d, before)
	}
}

// Task 419: the two old addresses.
func TestOldMatchAddressesKeepWhatWasTyped(t *testing.T) {
	site := &testvine.Site{}
	saga := site.Add("Saga", 2012, 66, "Image")
	site.AddIssues(saga, 66)
	root := t.TempDir()
	for n := 1; n < 4; n++ {
		tagged(t, root, fmt.Sprintf("Saga (2012)/Saga %03d.cbz", n), "")
	}
	srv := withVine(t, site)
	mustScan(t, srv, root)
	srv.Enrichment.Kick()
	id, _ := matchedTo(t, srv)
	comic := detail(t, srv, id).Issues[0].ID
	call(t, srv, "PATCH", "/series/"+id+"/metadata", `{"description":"mine","publisher":"Me","writer":"Ann"}`, nil)
	call(t, srv, "PATCH", "/comics/"+comic+"/metadata", `{"title":"mine","summary":"also mine","cover_date":"2001","colorist":"Col"}`, nil)
	for _, step := range [][2]string{
		{"/enrichment/" + id + "/match", `{"volume_id":0}`},
		{"/enrichment/" + id + "/match", fmt.Sprintf(`{"volume_id":%d}`, saga)},
		{"/enrichment/" + id + "/requeue", ``},
	} {
		if code := call(t, srv, "POST", step[0], step[1], nil); code != 200 {
			t.Fatalf("%s = %d", step[0], code)
		}
		d := detail(t, srv, id)
		if i := d.Issues[0]; d.Description != "mine" || d.Publisher != "Me" || d.Writer != "Ann" || i.Title != "mine" || i.Summary != "also mine" || i.CoverDate != "2001" {
			t.Errorf("after %s %s: %+v", step[0], step[1], d)
		}
		if step[1] != `{"volume_id":0}` {
			matchedTo(t, srv)
		}
	}
}

// Task 405.
func TestTypedDateAndPeople(t *testing.T) {
	site := &testvine.Site{}
	saga := site.Add("Saga", 2012, 66, "Image")
	site.AddIssues(saga, 66)
	root := t.TempDir()
	for n := 1; n < 4; n++ {
		tagged(t, root, fmt.Sprintf("Saga (2012)/Saga %03d.cbz", n), "<Inker>Ink</Inker><Colorist>Old Col</Colorist><Year>2012</Year><Month>3</Month>")
	}
	srv := withVine(t, site)
	mustScan(t, srv, root)
	id := onlySeries(t, srv)
	comic := detail(t, srv, id).Issues[0].ID
	people := func() map[string]string {
		t.Helper()
		var p map[string]string
		if code := call(t, srv, "GET", "/comics/"+comic+"/people", "", &p); code != 200 {
			t.Fatalf("people = %d", code)
		}
		return p
	}
	if p := people(); p["inker"] != "Ink" || p["colorist"] != "Old Col" || p["writer"] != "W" || p["editor"] != "" {
		t.Errorf("before: %v", p)
	}
	patch := func(body string, want int) {
		t.Helper()
		if code := call(t, srv, "PATCH", "/comics/"+comic+"/metadata", body, nil); code != want {
			t.Fatalf("%s = %d, want %d", body, code, want)
		}
	}
	for _, bad := range []string{"soon", "2012-13", "2012-02-31", "12", "0001"} {
		patch(`{"cover_date":"`+bad+`"}`, 400)
	}
	patch(`{"cover_date":"1999-6-1","colorist":"New Col,  Another","letterer":"Let","inker":""}`, 204)
	check := func(when string) {
		t.Helper()
		if i := detail(t, srv, id).Issues[0]; i.CoverDate != "1999-06-01" {
			t.Errorf("%s: date %q", when, i.CoverDate)
		}
		if p := people(); p["colorist"] != "New Col, Another" || p["letterer"] != "Let" || p["inker"] != "" || p["writer"] != "W" {
			t.Errorf("%s: %v", when, p)
		}
		var credits []store.Creator
		if code := call(t, srv, "GET", "/creators/issues/"+comic, "", &credits); code != 200 {
			t.Fatalf("%s: credits = %d", when, code)
		}
		if s := fmt.Sprint(credits); !strings.Contains(s, "New Col colorist") || !strings.Contains(s, "Let letterer") || strings.Contains(s, "Old Col") {
			t.Errorf("%s: credits %s", when, s)
		}
		var info map[string]any
		call(t, srv, "GET", "/comics/"+comic+"/info", "", &info)
		if info["colorist"] != "New Col, Another" || info["inker"] != nil {
			t.Errorf("%s: info %v", when, info)
		}
	}
	check("typed")
	srv.Enrichment.Kick()
	matchedTo(t, srv)
	check("after a match")
	mustScan(t, srv, root)
	check("after a scan")
	src, err := srv.Store.WritebackSource(comic)
	if err != nil || src.People["colorist"] != "New Col, Another" || src.CoverYear != 1999 || src.CoverMonth != 6 {
		t.Errorf("for the file: %+v %v", src, err)
	}
	if typed := detailsOf(t, srv, id).Issues[comic]; !reflect.DeepEqual(typed, []string{"cover_date", "inker", "colorist", "letterer"}) {
		t.Errorf("typed %q", typed)
	}
	if code := call(t, srv, "POST", "/comics/"+comic+"/metadata/reset", `{"fields":["cover_date","inker","colorist","letterer"]}`, nil); code != 204 {
		t.Fatalf("reset = %d", code)
	}
	if p := people(); p["colorist"] != "Old Col" || p["inker"] != "Ink" || p["letterer"] != "" {
		t.Errorf("handed back: %v", p)
	}
	if i := detail(t, srv, id).Issues[0]; i.CoverDate == "" || strings.HasPrefix(i.CoverDate, "1999") {
		t.Errorf("handed back: date %q", i.CoverDate)
	}
}

// Task 406.
func TestCharactersAndTeamsOfATaggedComic(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Batman/Batman 001.cbz", "<Characters>Batman, Robin , batman</Characters><Teams>Justice League</Teams>")
	tagged(t, root, "Batman/Batman 002.cbz", "")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	issues := detail(t, srv, onlySeries(t, srv)).Issues
	if !reflect.DeepEqual(issues[0].Characters, []string{"Batman", "Robin"}) || !reflect.DeepEqual(issues[0].Teams, []string{"Justice League"}) {
		t.Errorf("%q %q", issues[0].Characters, issues[0].Teams)
	}
	if issues[1].Characters != nil || issues[1].Teams != nil {
		t.Errorf("%+v", issues[1])
	}
}

// Task 382.
func TestMissingDetailsAreListed(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Full (2012)/Full 001.cbz", "<Publisher>Image</Publisher><Year>2012</Year>")
	tagged(t, root, "Bare/Bare 001.cbz", "")
	tagged(t, root, "Bare/Bare special.cbz", "")
	tagged(t, root, "Single/Single.cbz", "<Publisher>Image</Publisher><Year>2012</Year>")
	tagged(t, root, "Gone/Gone 001.cbz", "")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	if err := srv.Store.SetSeriesHidden([]string{"gone"}, true); err != nil {
		t.Fatal(err)
	}
	var m struct {
		Publisher, Year []missingSeries
		Number          []store.NoNumber
	}
	if code := call(t, srv, "GET", "/library/missing", "", &m); code != 200 {
		t.Fatal(code)
	}
	bare := []missingSeries{{"bare", "Bare"}}
	if !reflect.DeepEqual(m.Publisher, bare) || !reflect.DeepEqual(m.Year, bare) {
		t.Errorf("%+v", m)
	}
	if len(m.Number) != 1 || m.Number[0].File != "Bare special.cbz" || m.Number[0].Series != "Bare" {
		t.Errorf("numbers: %+v", m.Number)
	}
}

// Task 412.
func TestTheLibraryAsATable(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Æon Flux/Æon Flux 001.cbz", "<Title>=SUM(1) &amp; &lt;more&gt;</Title><Year>2012</Year><Month>3</Month>")
	tagged(t, root, "Æon Flux/Æon Flux 1.5.cbz", "")
	tagged(t, root, "Gone/Gone 001.cbz", "")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	if err := srv.Store.SetSeriesHidden([]string{"gone"}, true); err != nil {
		t.Fatal(err)
	}
	srv.AuthOff = true
	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/table", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "Comics.xlsx") {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	if to := os.Getenv("TABLE_OUT"); to != "" { // to open it in another program
		_ = os.WriteFile(to, rec.Body.Bytes(), 0o644)
	}
	z, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		f, err := z.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(f)
		return string(b)
	}
	texts, sheet := read("xl/sharedStrings.xml"), read("xl/worksheets/sheet1.xml")
	for _, want := range []string{"Æon Flux", "=SUM(1) &amp; &lt;more&gt;", ">1.5<", ">2012-03<", ">W<", "Match"} {
		if !strings.Contains(texts, want) {
			t.Errorf("no %q in %s", want, texts)
		}
	}
	if strings.Contains(texts, "Gone") || !strings.Contains(sheet, `<c r="B2"><v>1</v></c>`) || strings.Contains(sheet, "<f>") {
		t.Errorf("%s\n%s", texts, sheet)
	}
}

// Task 413.
func TestSmartListsAreTrimmedAndRefused(t *testing.T) {
	srv := newTestServer(t)
	good := `[{"field":"publisher","op":"eq","value":" Image "}]`
	for body, want := range map[string]int{
		`{"name":"","conditions":` + good + `}`:                                            400,
		`{"name":"   ","conditions":` + good + `}`:                                         400,
		`{"name":"x","conditions":[{"field":"smell","op":"eq","value":"a"}]}`:              400,
		`{"name":"x","conditions":[{"field":"publisher","op":"smells like","value":"a"}]}`: 400,
	} {
		if code := call(t, srv, "POST", "/smart-filters", body, nil); code != want {
			t.Errorf("%s = %d, want %d", body, code, want)
		}
	}
	if code := call(t, srv, "POST", "/smart-filters", `{"name":"  Mine ","conditions":`+good+`}`, nil); code >= 300 {
		t.Fatalf("a good one = %d", code)
	}
	list, err := srv.Store.ListSmartFilters()
	if err != nil || len(list) != 1 || list[0].Name != "Mine" || !strings.Contains(list[0].Conditions, `"value":"Image"`) {
		t.Errorf("%+v %v", list, err)
	}
}

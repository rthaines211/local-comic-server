package server

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func TestAnnualFolder(t *testing.T) {
	cases := []struct {
		dir  string
		keys []string
		year int
	}{
		{"DC/Batman Annual (2016)", []string{"batman"}, 2016},
		{"DC/The Amazing Spider-Man Annual (1964)", []string{"amazingspiderman"}, 1964},
		{"DC/Absolute Batman 2025 Annual (2025)", []string{"absolutebatman2025", "absolutebatman"}, 2025},
		{"DC/Nightwing 2024 Annual", []string{"nightwing2024", "nightwing"}, 2024},
		{"DC/Batman Annuals", []string{"batman"}, 0},
		{"Batman (2016)/Annuals", []string{"batman"}, 0},
		{"Batman (2016)/Annual (2017)", []string{"batman"}, 2017},
		{"DC/Batman (2016)", nil, 0},
		{"DC/Batman Annuals TPB (2019)", nil, 0},
		{"DC/Annualized (2016)", nil, 0},
		// Specials (task 136).
		{"Marvel/Giant-Size X-Men (1975)", []string{"xmen"}, 1975},
		{"Marvel/Giant Size X Men", []string{"xmen"}, 0},
		{"Marvel/Amazing Spider-Man King-Size Special (1965)", []string{"amazingspiderman"}, 1965},
		{"DC/Batman 80-Page Giant (1998)", []string{"batman"}, 1998},
		{"DC/JLA 80 Page Giant", []string{"jla"}, 0},
		{"DC/Batman 100-Page Super Spectacular", []string{"batman"}, 0},
		{"DC/Superman Special (1983)", []string{"superman"}, 1983},
		{"DC/Superman 2018 Special", []string{"superman2018", "superman"}, 2018},
		{"DC/Special Forces (2007)", nil, 0},
		{"DC/Batman/Specials", nil, 0},
		{"DC/Superman Special TPB", nil, 0},
		{"DC/Giant Days (2015)", nil, 0},
	}
	for _, c := range cases {
		keys, year, ok := annualFolder("/lib/" + c.dir)
		if ok != (c.keys != nil) || !reflect.DeepEqual(keys, c.keys) || year != c.year {
			t.Errorf("annualFolder(%q) = %v %d %v, want %v %d", c.dir, keys, year, ok, c.keys, c.year)
		}
	}
}

func TestPickRun(t *testing.T) {
	r40 := run{id: "1940", start: "1940", first: "1940-04", last: "2011-10"}
	r11 := run{id: "2011", start: "2011", first: "2011-11", last: "2016-07"}
	r16 := run{id: "2016", start: "2016", first: "2016-08", last: "2025-08"}
	cases := []struct {
		name, date  string
		year        int
		runs        []run
		id, suggest string
	}{
		{"the run it came out during", "2012-07", 0, []run{r40, r11, r16}, "2011", ""},
		{"two runs in one year, by month", "2016-05", 0, []run{r40, r11, r16}, "2011", ""},
		{"two runs in one year, only the year known", "2016", 0, []run{r11, r16}, "", "2016"},
		{"its run isn't in the library", "2012-07", 0, []run{r40}, "", "1940"},
		{"older than every run here", "1961", 0, []run{r11, r16}, "", ""},
		{"a run still going", "2025-10", 0, []run{r16}, "2016", ""},
		{"long after", "2026-03", 0, []run{r16}, "", "2016"},
		{"the only series, no years at all", "", 0, []run{{id: "x"}}, "x", ""},
		{"the only series, no dates in it, same year", "2016", 0, []run{{id: "x", start: "2016"}}, "x", ""},
		{"the only series, no dates in it, later year", "2018", 0, []run{{id: "x", start: "2016"}}, "", "x"},
		{"the only series has no year", "2018", 0, []run{{id: "x"}}, "x", ""},
		{"no date and two series", "", 0, []run{r11, r16}, "", ""},
		{"it began before this run", "2012-02", 1961, []run{r40, r11}, "", "1940"},
		{"in the series' own folder", "2030", 0, []run{r11, {id: "in", holds: true}}, "in", ""},
	}
	for _, c := range cases {
		if id, suggest := pickRun(c.date, c.year, c.runs); id != c.id || suggest != c.suggest {
			t.Errorf("%s: pickRun = %q, %q, want %q, %q", c.name, id, suggest, c.id, c.suggest)
		}
	}
}

func TestReadingOrder(t *testing.T) {
	b, err := os.ReadFile("testdata/reading_order.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string
		Issues [][]string
		Want   []string
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		var in []IssueResponse
		for _, i := range c.Issues {
			r := IssueResponse{ID: i[0], CoverDate: i[1], Annual: len(i) > 2}
			if len(i) > 3 {
				r.ReadAfter = i[3]
			}
			in = append(in, r)
		}
		var got []string
		for _, i := range ReadingOrder(in) {
			got = append(got, i.ID)
		}
		if !reflect.DeepEqual(got, c.Want) {
			t.Errorf("%s: %v, want %v", c.Name, got, c.Want)
		}
	}
}

// comic writes a CBZ that says when it came out; date "" says nothing.
func comic(t *testing.T, root, rel, date string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, _ := zw.Create("ComicInfo.xml")
	when := ""
	if y, m, ok := strings.Cut(date, "-"); y != "" {
		when = "<Year>" + y + "</Year>"
		if n, err := strconv.Atoi(m); ok && err == nil {
			when += fmt.Sprintf("<Month>%d</Month>", n)
		}
	}
	fmt.Fprintf(w, "<ComicInfo><Writer>W</Writer><Publisher>DC</Publisher>%s</ComicInfo>", when)
	p, _ := zw.Create("page001.jpg")
	p.Write([]byte("not a picture"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func call(t *testing.T, srv *Server, method, path, body string, out any) int {
	t.Helper()
	srv.AuthOff = true
	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
	}
	return rec.Code
}

func names(issues []IssueResponse) []string {
	var out []string
	for _, i := range issues {
		n := strings.TrimSuffix(i.Name, ".cbz")
		if i.Annual {
			n += "*"
		}
		out = append(out, n)
	}
	return out
}

// annualLibrary is laid out the ways annuals are: beside their series (Comic
// Vine's way), in a folder inside it, and among its issues.
func annualLibrary(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	comic(t, root, "Batman (2011)/Batman 001 (2011).cbz", "2011-11")
	comic(t, root, "Batman (2011)/Batman 052 (2016).cbz", "2016-07")
	comic(t, root, "Batman (2016)/Batman 001 (2016).cbz", "2016-08")
	comic(t, root, "Batman (2016)/Batman 010 (2017).cbz", "2017-01")
	comic(t, root, "Batman (2016)/Batman 011 (2017).cbz", "2017-02")
	comic(t, root, "Batman (2016)/Batman 050 (2018).cbz", "2018-09")
	comic(t, root, "Batman Annual (2016)/Batman Annual 001 (2016).cbz", "2017-01")
	comic(t, root, "Batman Annual (2016)/Batman Annual 002 (2017).cbz", "2018-01")
	comic(t, root, "Batman Annual (2012)/Batman Annual 001 (2012).cbz", "2012-07")
	comic(t, root, "Saga (2012)/Saga 001 (2012).cbz", "2012-03")
	comic(t, root, "Saga (2012)/Annuals/Saga Annual 001.cbz", "")
	comic(t, root, "Nova (2015)/Nova 001 (2015).cbz", "2015-11")
	comic(t, root, "Nova (2015)/Nova 002 (2016).cbz", "2016-01")
	comic(t, root, "Nova (2015)/Nova Annual 001 (2015).cbz", "2015-12")
	comic(t, root, "Flash Annual (1987)/Flash Annual 001 (1987).cbz", "1987-09")
	comic(t, root, "Flash (2016)/Flash 001 (2016).cbz", "2016-08")
	srv := joinServer(t)
	scan(t, srv, root)
	return srv, root
}

func detail(t *testing.T, srv *Server, id string) SeriesDetailResponse {
	t.Helper()
	var d SeriesDetailResponse
	if code := call(t, srv, "GET", "/library/"+id, "", &d); code != http.StatusOK {
		t.Fatalf("GET /library/%s = %d", id, code)
	}
	return d
}

func TestScanShowsAnnualsInTheirSeries(t *testing.T) {
	srv, root := annualLibrary(t)

	// On disk and in matching nothing is joined.
	wantSeries(t, srv.Store, "batman-2011", "batman-2016", "batman-annual-2016", "batman-annual-2012",
		"saga-2012", "saga-2012--annuals", "nova-2015", "flash-annual-1987", "flash-2016")

	var lib []LibrarySeriesResponse
	call(t, srv, "GET", "/library", "", &lib)
	counts := map[string]int{}
	for _, s := range lib {
		counts[s.ID] = s.IssueCount
	}
	if want := map[string]int{"batman-2011": 3, "batman-2016": 6, "saga-2012": 2, "nova-2015": 3,
		"flash-annual-1987": 1, "flash-2016": 1}; !reflect.DeepEqual(counts, want) {
		t.Fatalf("library = %v, want %v", counts, want)
	}

	d := detail(t, srv, "batman-2016")
	if got, want := names(d.Issues), []string{"Batman 001 (2016)", "Batman 010 (2017)", "Batman 011 (2017)", "Batman 050 (2018)",
		"Batman Annual 001 (2016)*", "Batman Annual 002 (2017)*"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batman = %v, want %v", got, want)
	}
	// SpinRack 1.2 shows a number as "#1", so an annual keeps its own apart.
	if a := d.Issues[4]; a.Number != "" || a.AnnualNumber != "1" || a.IssueNumber() != "1" || d.Issues[0].Number != "1" || d.Issues[0].AnnualNumber != "" {
		t.Fatalf("annual's number = %+v", a)
	}
	if d.Issues[4].AnnualSeriesID != "batman-annual-2016" || d.Issues[4].CoverDate != "2017-01" {
		t.Fatalf("annual = %+v", d.Issues[4])
	}
	if len(d.AnnualSeries) != 1 || d.AnnualSeries[0].Name != "Batman Annual (2016)" {
		t.Fatalf("annual_series = %+v", d.AnnualSeries)
	}
	if got, want := names(ReadingOrder(d.Issues)), []string{"Batman 001 (2016)", "Batman 010 (2017)", "Batman Annual 001 (2016)*",
		"Batman 011 (2017)", "Batman Annual 002 (2017)*", "Batman 050 (2018)"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reading order = %v, want %v", got, want)
	}

	nova := detail(t, srv, "nova-2015")
	if got, want := names(nova.Issues), []string{"Nova 001 (2015)", "Nova 002 (2016)", "Nova Annual 001 (2015)*"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nova = %v, want %v", got, want)
	}
	if nova.Issues[2].AnnualSeriesID != "" || len(nova.AnnualSeries) != 0 {
		t.Fatalf("an annual in the series' own folder can't be taken out: %+v", nova.Issues[2])
	}

	// By itself it is an ordinary series.
	flash := detail(t, srv, "flash-annual-1987")
	if !flash.IsAnnual || flash.Issues[0].Annual || flash.AnnualSuggestion != nil {
		t.Fatalf("flash annual = %+v", flash)
	}

	// Nothing changed: the next scan leaves it all alone.
	before := queryInt(t, srv.Store, `SELECT COUNT(*) FROM series_annuals WHERE parent_id IS NOT NULL`)
	mustExec(t, srv.Store, `UPDATE series SET updated_at = '2001-01-01 00:00:00'`)
	scan(t, srv, root)
	if n := queryInt(t, srv.Store, `SELECT COUNT(*) FROM series WHERE updated_at > '2002-01-01'`); n != 0 || before != 3 {
		t.Fatalf("a rescan touched %d series; %d links", n, before)
	}
}

func TestAnnualUndoAndOverrides(t *testing.T) {
	srv, root := annualLibrary(t)
	var sync SyncResponse
	call(t, srv, "GET", "/sync?since=0", "", &sync)
	if len(sync.SeriesIDs) != 6 || len(sync.Series) != 6 {
		t.Fatalf("sync = %v", sync.SeriesIDs)
	}

	// Undo.
	mustExec(t, srv.Store, `UPDATE series SET updated_at = '2001-01-01 00:00:00'`)
	if code := call(t, srv, "PUT", "/library/batman-annual-2016/annual-of", `{"series_id": null}`, nil); code != http.StatusNoContent {
		t.Fatalf("undo = %d", code)
	}
	var delta SyncResponse
	call(t, srv, "GET", "/sync?since=1000000000000", "", &delta)
	sent := map[string]int{}
	for _, s := range delta.Series {
		sent[s.ID] = s.IssueCount
	}
	if want := map[string]int{"batman-2016": 4, "batman-annual-2016": 2}; !reflect.DeepEqual(sent, want) || len(delta.SeriesIDs) != 7 {
		t.Fatalf("after undo sync sent %v, ids %v", sent, delta.SeriesIDs)
	}
	scan(t, srv, root)
	if d := detail(t, srv, "batman-2016"); len(d.Issues) != 4 {
		t.Fatalf("a scan overruled the user: %v", names(d.Issues))
	}

	// The user's own pick, which no scan would make.
	call(t, srv, "PUT", "/library/flash-annual-1987/annual-of", `{"series_id": "flash-2016"}`, nil)
	scan(t, srv, root)
	if d := detail(t, srv, "flash-2016"); len(d.Issues) != 2 || !d.Issues[1].Annual {
		t.Fatalf("flash = %v", names(d.Issues))
	}

	// Back to automatic.
	call(t, srv, "DELETE", "/library/batman-annual-2016/annual-of", "", nil)
	call(t, srv, "DELETE", "/library/flash-annual-1987/annual-of", "", nil)
	if a, b := detail(t, srv, "batman-2016"), detail(t, srv, "flash-2016"); len(a.Issues) != 6 || len(b.Issues) != 1 {
		t.Fatalf("automatic again: batman %v, flash %v", names(a.Issues), names(b.Issues))
	}

	// Refusals.
	for path, body := range map[string]string{
		"/library/batman-2016/annual-of":        `{"series_id": "batman-2016"}`,
		"/library/batman-2016/annual-of?x":      `{"series_id": "saga-2012"}`, // it has annuals in it
		"/library/flash-annual-1987/annual-of":  `{"series_id": "batman-annual-2012"}`,
		"/library/flash-annual-1987/annual-of?": `nope`,
	} {
		if code := call(t, srv, "PUT", path, body, nil); code != http.StatusBadRequest {
			t.Errorf("PUT %s %s = %d, want 400", path, body, code)
		}
	}
	if code := call(t, srv, "PUT", "/library/flash-annual-1987/annual-of", `{"series_id": "nobody"}`, nil); code != http.StatusNotFound {
		t.Errorf("unknown parent = %d", code)
	}

	// Reading order.
	d := detail(t, srv, "batman-2016")
	a1, last := d.Issues[4].ID, d.Issues[2].ID
	if code := call(t, srv, "PUT", "/comics/"+a1+"/read-after", `{"after": "`+last+`"}`, nil); code != http.StatusNoContent {
		t.Fatalf("read-after = %d", code)
	}
	if d = detail(t, srv, "batman-2016"); d.Issues[4].ReadAfter != last {
		t.Fatalf("read_after = %q", d.Issues[4].ReadAfter)
	}
	call(t, srv, "PUT", "/comics/"+a1+"/read-after", `{"after": ""}`, nil)
	if d = detail(t, srv, "batman-2016"); d.Issues[4].ReadAfter != "" {
		t.Fatalf("read_after = %q", d.Issues[4].ReadAfter)
	}
	if code := call(t, srv, "PUT", "/comics/nobody/read-after", `{"after": "end"}`, nil); code != http.StatusNotFound {
		t.Errorf("unknown comic = %d", code)
	}
}

func TestAnnualsKeepProgressQueuesAndCollections(t *testing.T) {
	srv, root := annualLibrary(t)
	d := detail(t, srv, "batman-2016")
	for _, i := range d.Issues {
		if err := srv.Store.UpsertProgress(store.Progress{ComicID: i.ID, CurrentPage: 1, TotalPages: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if d = detail(t, srv, "batman-2016"); d.ReadCount != 6 || d.IssueCount != 6 {
		t.Fatalf("read %d of %d", d.ReadCount, d.IssueCount)
	}
	var done []LibrarySeriesResponse
	call(t, srv, "GET", "/library?status=completed", "", &done)
	if len(done) != 1 || done[0].ID != "batman-2016" {
		t.Fatalf("completed = %+v", done)
	}

	if err := srv.Store.UpsertQueue(store.Queue{ID: "q", Name: "Q"}, []string{"batman-annual-2012", "batman-2011", "saga-2012"}); err != nil {
		t.Fatal(err)
	}
	var queues []QueueResponse
	call(t, srv, "GET", "/queues", "", &queues)
	if want := []string{"batman-2011", "saga-2012"}; !reflect.DeepEqual(queues[0].SeriesIDs, want) {
		t.Fatalf("queue = %v, want %v", queues[0].SeriesIDs, want)
	}

	var found struct {
		Series []struct{ ID string }
		Issues []struct {
			SeriesID string `json:"series_id"`
		}
	}
	call(t, srv, "GET", "/search?q=batman+annual+2012", "", &found)
	if len(found.Series) != 0 || len(found.Issues) != 1 || found.Issues[0].SeriesID != "batman-2011" {
		t.Fatalf("search = %+v", found)
	}

	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, httptest.NewRequest("GET", "/opds/series/nova-2015", nil))
	if body := rec.Body.String(); !strings.Contains(body, "Nova (2015) Annual #1") || strings.Index(body, "Annual #1") < strings.Index(body, "Nova (2015) #2") {
		t.Fatalf("opds = %s", body)
	}

	// The annual's folder goes: the series is as it was.
	if err := os.RemoveAll(filepath.Join(root, "Batman Annual (2016)")); err != nil {
		t.Fatal(err)
	}
	scan(t, srv, root)
	if d = detail(t, srv, "batman-2016"); len(d.Issues) != 4 || len(d.AnnualSeries) != 0 {
		t.Fatalf("batman = %v", names(d.Issues))
	}
}

// An unsure annual stays apart and says what it likely belongs to, and a link
// that was sure once isn't dropped when it no longer is.
func TestAnnualSuggestionAndStaying(t *testing.T) {
	root := t.TempDir()
	comic(t, root, "Batman (1940)/Batman 700 (2010).cbz", "2010-08")
	comic(t, root, "Batman (1940)/Batman 713 (2011).cbz", "2011-10")
	comic(t, root, "Batman Annual (2012)/Batman Annual 001 (2012).cbz", "2012-07")
	comic(t, root, "Batman Annual (1961)/Batman Annual 028 (2011).cbz", "2011-02")
	srv := joinServer(t)
	scan(t, srv, root)
	a := detail(t, srv, "batman-annual-2012")
	if a.AnnualSuggestion == nil || a.AnnualSuggestion.ID != "batman-1940" {
		t.Fatalf("suggestion = %+v", a.AnnualSuggestion)
	}
	if d := detail(t, srv, "batman-1940"); len(d.Issues) != 3 {
		t.Fatalf("batman = %v", names(d.Issues))
	}
	if err := os.Remove(filepath.Join(root, "Batman (1940)", "Batman 713 (2011).cbz")); err != nil {
		t.Fatal(err)
	}
	scan(t, srv, root)
	if d := detail(t, srv, "batman-1940"); len(d.Issues) != 2 || !d.Issues[1].Annual {
		t.Fatalf("batman = %v", names(d.Issues))
	}
	// The run it belongs to arrives.
	comic(t, root, "Batman (2011)/Batman 001 (2011).cbz", "2011-11")
	comic(t, root, "Batman (2011)/Batman 020 (2013).cbz", "2013-07")
	scan(t, srv, root)
	if a, b := detail(t, srv, "batman-2011"), detail(t, srv, "batman-1940"); len(a.Issues) != 3 || len(b.Issues) != 2 {
		t.Fatalf("batman 2011 = %v, 1940 = %v", names(a.Issues), names(b.Issues))
	}
}

// Task 136: three kinds of specials join their series, and can be taken out.
func TestSpecialsJoinTheirSeries(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	comic(t, root, "X-Men (1963)/X-Men 093.cbz", "1975-04")
	comic(t, root, "X-Men (1963)/X-Men 094.cbz", "1975-08")
	comic(t, root, "Giant-Size X-Men (1975)/Giant-Size X-Men 001.cbz", "1975-05")
	comic(t, root, "Batman (1940)/Batman 550.cbz", "1998-01")
	comic(t, root, "Batman (1940)/Batman 560.cbz", "1998-12")
	comic(t, root, "Batman 80-Page Giant (1998)/Batman 80-Page Giant 001.cbz", "1998-08")
	comic(t, root, "Superman (2018)/Superman 001.cbz", "2018-09")
	comic(t, root, "Superman (2018)/Superman Special 001.cbz", "2018-07") // among the issues
	comic(t, root, "Superman (2018)/Superman 002 - The Special.cbz", "2018-10")
	comic(t, root, "Special Forces (2007)/Special Forces 001.cbz", "2007-10")
	comic(t, root, "Flash Special (1990)/Flash Special 001.cbz", "1990-01") // of no series here
	mustScan(t, srv, root)

	specials := func(id string) string {
		var d SeriesDetailResponse
		if code := call(t, srv, "GET", "/library/"+id, "", &d); code != 200 {
			t.Fatalf("%s: %d", id, code)
		}
		var out []string
		for _, i := range d.Issues {
			if i.Annual {
				out = append(out, i.Name+"#"+i.AnnualNumber)
			}
		}
		return strings.Join(out, ", ")
	}
	for id, want := range map[string]string{
		"x-men-1963": "Giant-Size X-Men 001.cbz#1", "batman-1940": "Batman 80-Page Giant 001.cbz#1", "superman-2018": "Superman Special 001.cbz#1",
		"special-forces-2007": "", "flash-special-1990": "",
	} {
		if got := specials(id); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}

	// Undo.
	if code := call(t, srv, "PUT", "/library/giant-size-x-men-1975/annual-of", `{"series_id":null}`, nil); code != 204 {
		t.Fatalf("taking it out: %d", code)
	}
	mustScan(t, srv, root)
	if got := specials("x-men-1963"); got != "" {
		t.Errorf("taken out, and still there: %q", got)
	}
}

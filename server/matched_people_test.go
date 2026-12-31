package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/store"
)

// Task 374: other apps get what the match says of a series without details of its own.
func TestOPDSHasTheMatchedDetails(t *testing.T) {
	f := newShelvesFixture(t)
	if err := f.srv.Store.UpsertSeries(store.Series{ID: "plain", Name: "Plain", FolderPath: f.dir + "/plain", IssueCount: 2}); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Store.ReplaceIssues("plain", []store.Issue{
		{ID: store.PathToID("plain/a.cbz"), SeriesID: "plain", Filename: "a.cbz", Number: "1", Position: 0},
		{ID: store.PathToID("plain/b.cbz"), SeriesID: "plain", Filename: "b.cbz", Number: "2", Position: 1},
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{SeriesID: "plain", VolumeID: 5, Publisher: "Oni Press", StartYear: 2004,
		Creators: `[{"id":1,"name":"Bryan O'Malley","role":"writer"},{"id":2,"name":"Ann Cover","role":"cover"}]`, Status: "auto"}); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Store.UpsertIssueEnrichment(store.IssueEnrichment{IssueID: store.PathToID("plain/b.cbz"), VineID: 9,
		Creators: `[{"id":3,"name":"Jen Two","role":"writer"},{"id":4,"name":"Al Too","role":"writer, artist"}]`}); err != nil {
		t.Fatal(err)
	}
	list := f.get(t, "/opds/series").Body.String()
	for _, want := range []string{"Oni Press", "2004", "Bryan O"} {
		if !strings.Contains(list, want) {
			t.Errorf("the list of series doesn't say %s", want)
		}
	}
	for _, path := range []string{"/opds/writers", "/opds/publishers"} {
		if b := f.get(t, path).Body.String(); !strings.Contains(b, "Bryan O") && !strings.Contains(b, "Oni Press") {
			t.Errorf("%s lacks the match's", path)
		}
	}
	issues := f.get(t, "/opds/series/plain").Body.String()
	one, two, _ := strings.Cut(issues, "Plain #2")
	if !strings.Contains(one, "<name>Bryan O") || !strings.Contains(one, "2004") {
		t.Errorf("issue 1: %s", one)
	}
	if !strings.Contains(two, "<name>Jen Two</name>") || !strings.Contains(two, "<name>Al Too</name>") || strings.Contains(two, "Bryan") {
		t.Errorf("issue 2 has its own writers: %s", two)
	}
}

// Task 416.
func TestACoverArtistDidNotDrawTheSeries(t *testing.T) {
	f := newShelvesFixture(t)
	if err := f.srv.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{SeriesID: "y", VolumeID: 5, Status: "auto",
		Creators: `[{"id":1,"name":"Pia Guerra","role":"penciler, cover"},{"id":2,"name":"J.G. Jones","role":"cover"},{"id":3,"name":"Mas One","role":"cover artist"},{"id":4,"name":"Mas Two","role":"cover pencils"}]`}); err != nil {
		t.Fatal(err)
	}
	var one struct{ Penciller string }
	if code := call(t, f.srv, "GET", "/library/y", "", &one); code != 200 || one.Penciller != "Pia Guerra" {
		t.Errorf("%d: the series is drawn by %q", code, one.Penciller)
	}
	if rec := get(f.srv.NewRouter(), "/facets/penciller"); rec.Code != 200 || strings.Contains(rec.Body.String(), "J.G. Jones") {
		t.Errorf("the list of artists: %d %s", rec.Code, rec.Body)
	}
}

// Task 423: "Brian K. Vaughan [1234]" is what the files say.
func TestNoNumbersAfterNames(t *testing.T) {
	f := newShelvesFixture(t)
	db := f.srv.Store.DB()
	for _, q := range []string{
		`UPDATE series SET penciller = 'Fiona Staples [55], Ann Two [66]' WHERE id = 'saga'`,
		`UPDATE issues SET writer = 'Brian K. Vaughan [1234], Steven T. Seagle [7]' WHERE series_id = 'saga'`,
		`INSERT INTO reading_sessions (comic_id, series_id, started_at, ended_at, pages_read, duration_s) SELECT id, 'saga', '2026-12-30 10:00:00', '2026-12-30 10:10:00', 20, 600 FROM issues WHERE series_id = 'saga'`,
		`INSERT INTO series_enrichment (series_id, comicvine_volume_id, enriched_at, creators, status, manual_fields) VALUES ('y', 0, 0, '[{"name":"Brian K. Vaughan [1234]","role":"writer"}]', 'manual', '["creators"]')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	var made any
	call(t, f.srv, "POST", "/smart-filters", `{"name":"BKV","match_mode":"all","rules":[{"field":"writer","op":"eq","value":"Brian K. Vaughan [1234]"}]}`, &made)
	h := f.srv.NewRouter()
	for _, path := range []string{"/library", "/library/saga", "/library/y", "/sync?since=0", "/facets/writer", "/facets/penciller", "/stats/summary",
		"/library?writer=Brian+K.+Vaughan", "/library?writer=Brian+K.+Vaughan+%5B1234%5D", "/creators", "/smart-filters/1/series",
		"/opds/series", "/opds/recent", "/opds/writers", "/opds/series/saga", "/opds/search?q=vaughan", "/opds/arcs/user:1"} {
		var body string
		if strings.HasPrefix(path, "/opds") {
			body = f.get(t, path).Body.String()
		} else {
			rec := get(h, path)
			if rec.Code != http.StatusOK {
				t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
			}
			body = rec.Body.String()
		}
		if strings.Contains(body, "[1234]") || strings.Contains(body, "[55]") || strings.Contains(body, "[7]") {
			t.Errorf("%s has a number after a name", path)
		}
		if strings.Contains(path, "aughan") || strings.Contains(path, "smart") {
			if !strings.Contains(body, "Saga") || strings.Contains(body, "Batman") {
				t.Errorf("%s doesn't find the series: %s", path, body)
			}
		}
	}
}

func TestPlainNames(t *testing.T) {
	for in, want := range map[string]string{
		"":                             "",
		"Scott Snyder":                 "Scott Snyder",
		"Scott Snyder [41720]":         "Scott Snyder",
		"Tom King [1], Clay Mann [22]": "Tom King, Clay Mann",
		"Tom King, Clay Mann[22]":      "Tom King, Clay Mann",
		"[A Collective], B [3]":        "[A Collective], B",
		"Studio [X9]":                  "Studio [X9]",
	} {
		if got := store.PlainNames(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Task 373: Credits in the reader.
func TestCreditsAreAskedForOnce(t *testing.T) {
	site := &testvine.Site{}
	saga := site.Add("Saga", 2012, 3, "Image")
	site.AddIssues(saga, 3)
	site.People = map[int][]comicvine.Creator{saga*1000 + 2: {{ID: 1, Name: "Brian K. Vaughan", Role: "writer"}, {ID: 2, Name: "Fiona Staples", Role: "artist, cover"}}}
	root := t.TempDir()
	tagged(t, root, "Saga (2012)/Saga 001.cbz", "")
	tagged(t, root, "Saga (2012)/Saga 002.cbz", "")
	srv := newTestServer(t)
	if err := ScanLibrary([]string{root}, srv.Store, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	srv.Enrichment = enrichment.NewWorker(srv.Store, site.Client(t)) // not started: it would ask by itself
	id := onlySeries(t, srv)
	if err := srv.Enrichment.Pick(id, saga); err != nil {
		t.Fatal(err)
	}
	asked := site.Others
	for range 2 {
		var who []store.Creator
		if code := call(t, srv, "GET", "/creators/issues/"+pathToID("Saga (2012)/Saga 002.cbz"), "", &who); code != 200 || len(who) != 2 || who[1].Name != "Fiona Staples" {
			t.Fatalf("%d %v", code, who)
		}
	}
	if site.Others != asked+1 {
		t.Errorf("asked %d times", site.Others-asked)
	}
	site.Down = true
	if code := call(t, srv, "GET", "/creators/issues/"+pathToID("Saga (2012)/Saga 001.cbz"), "", nil); code != http.StatusServiceUnavailable {
		t.Errorf("with ComicVine down: %d", code)
	}
}

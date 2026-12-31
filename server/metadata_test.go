package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// seedTestComic inserts a series (if missing) + a single issue row.
// Cannot reuse store/migrate_test.go:seedComic (internal package), so we
// replicate the minimal setup using the public store API.
// NOTE: replaces ALL issues for the series — call once per series or use
// seedTestComics for multi-issue series.
func seedTestComic(t *testing.T, s *store.Store, seriesID, comicID, filename string) {
	t.Helper()
	seedTestComics(t, s, seriesID, []store.Issue{
		{ID: comicID, SeriesID: seriesID, Filename: filename, Number: "1", Position: 0},
	})
}

// seedTestComics inserts a series + a list of issues in one call.
func seedTestComics(t *testing.T, s *store.Store, seriesID string, issues []store.Issue) {
	t.Helper()
	if err := s.UpsertSeries(store.Series{
		ID:         seriesID,
		Name:       seriesID,
		FolderPath: "/lib/" + seriesID,
		IssueCount: len(issues),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceIssues(seriesID, issues); err != nil {
		t.Fatal(err)
	}
}

func TestHandlePatchComicMetadata(t *testing.T) {
	srv := newTestServer(t)
	seedTestComic(t, srv.Store, "srs", "comic1", "a.cbz")

	// Valid patch → 204
	req := httptest.NewRequest("PATCH", "/comics/comic1/metadata",
		strings.NewReader(`{"title":"T","number":"7","format":"tpb"}`))
	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	// Writeback enqueued.
	id, ok, _ := srv.Store.NextWritebackJob()
	if !ok || id != "comic1" {
		t.Fatalf("writeback not enqueued: %q %v", id, ok)
	}

	// Unknown comic → 404.
	req = httptest.NewRequest("PATCH", "/comics/nope/metadata", strings.NewReader(`{"title":"x"}`))
	rec = httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}

	// All-nil patch → 400 empty patch.
	req = httptest.NewRequest("PATCH", "/comics/comic1/metadata", strings.NewReader(`{}`))
	rec = httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for empty patch, got %d", rec.Code)
	}

	// Invalid format → 400.
	req = httptest.NewRequest("PATCH", "/comics/comic1/metadata", strings.NewReader(`{"format":"magazine"}`))
	rec = httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for invalid format, got %d", rec.Code)
	}
}

func TestHandlePatchSeriesMetadata(t *testing.T) {
	srv := newTestServer(t)
	seedTestComics(t, srv.Store, "srs", []store.Issue{
		{ID: "comic1", SeriesID: "srs", Filename: "a.cbz", Number: "1", Position: 0},
		{ID: "comic2", SeriesID: "srs", Filename: "b.cbz", Number: "2", Position: 1},
	})

	req := httptest.NewRequest("PATCH", "/series/srs/metadata",
		strings.NewReader(`{"publisher":"P","year":1999,"genres":["Action"]}`))
	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}

	// Both issues enqueued for writeback.
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		id, ok, _ := srv.Store.NextWritebackJob()
		if !ok {
			t.Fatalf("expected 2 writeback jobs, got %d", i)
		}
		got[id] = true
		srv.Store.MarkWritebackDone(id)
	}
	if !got["comic1"] || !got["comic2"] {
		t.Fatalf("wrong jobs: %v", got)
	}

	// Unknown series → 404.
	req = httptest.NewRequest("PATCH", "/series/nope/metadata", strings.NewReader(`{"name":"x"}`))
	rec = httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", rec.Code)
	}

	// All-nil patch → 400 empty patch.
	req = httptest.NewRequest("PATCH", "/series/srs/metadata", strings.NewReader(`{}`))
	rec = httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for empty series patch, got %d", rec.Code)
	}
}

// A person who empties the year means it, whatever the files say.
func TestEmptiedYearStaysEmpty(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Saga/Saga 001.cbz", "<Year>2012</Year><Genre>Horror</Genre>")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	year := func() (int, string) {
		t.Helper()
		var sync SyncResponse
		call(t, srv, "GET", "/sync?since=0", "", &sync)
		return sync.Series[0].Year + sync.Series[0].StartYear, sync.Series[0].ID
	}
	was, id := year()
	if was != 2012 {
		t.Fatalf("year %d", was)
	}
	if code := call(t, srv, "PATCH", "/series/"+id+"/metadata", `{"year":0}`, nil); code != 204 {
		t.Fatal(code)
	}
	tagged(t, root, "Saga/Saga 001.cbz", "<Year>2013</Year><Genre>Horror</Genre><Title>Changed</Title>")
	mustScan(t, srv, root)
	if now, _ := year(); now != 0 {
		t.Errorf("year %d", now)
	}
}

// Emptying a comic's number or format is an edit too, which scans leave alone.
func TestEmptiedNumberAndFormatStayEmpty(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Saga/Saga v01 (2012) (TPB).cbz", "")
	tagged(t, root, "Saga/Saga v02 (2013) (TPB).cbz", "")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	issues := func() []IssueResponse {
		t.Helper()
		var sync SyncResponse
		call(t, srv, "GET", "/sync?since=0", "", &sync)
		return sync.Series[0].Issues
	}
	match := func() { // what a match fills in
		t.Helper()
		for _, i := range issues() {
			if err := srv.Store.SetIssueFormatIfBlank(i.ID, "tpb"); err != nil {
				t.Fatal(err)
			}
			if err := srv.Store.SetIssueNumberIfBlank(i.ID, "9"); err != nil {
				t.Fatal(err)
			}
		}
	}
	match()
	was := issues()
	for _, i := range was {
		if i.Number == "" || i.Format != "tpb" {
			t.Fatalf("%s: number %q, format %q", i.Name, i.Number, i.Format)
		}
	}
	if code := call(t, srv, "PATCH", "/comics/"+was[0].ID+"/metadata", `{"number":"","format":""}`, nil); code != 204 {
		t.Fatal(code)
	}
	mustScan(t, srv, root)
	match()
	for _, i := range issues() {
		if edited := i.ID == was[0].ID; edited != (i.Number == "") || edited != (i.Format == "") {
			t.Errorf("%s: number %q, format %q", i.Name, i.Number, i.Format)
		}
	}
}

func TestASeriesNeedsANameAndAYearThatCanBe(t *testing.T) {
	srv := newTestServer(t)
	seedTestComics(t, srv.Store, "srs", []store.Issue{{ID: "c1", SeriesID: "srs", Filename: "a.cbz", Number: "1"}})
	router := srv.NewRouter()
	patch := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("PATCH", "/series/srs/metadata", strings.NewReader(body)))
		return rec
	}
	if rec := patch(`{"name":"Night Courier","year":2016,"publisher":"P"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	srv.Store.MarkWritebackDone("c1")
	before, err := srv.Store.GetSeries("srs")
	if err != nil {
		t.Fatal(err)
	}

	for body, says := range map[string]string{
		`{"name":"","publisher":"Q"}`:   "A series needs a name.",
		`{"name":"  ","publisher":"Q"}`: "A series needs a name.",
		`{"year":-5,"publisher":"Q"}`:   "four digits",
		`{"year":16,"publisher":"Q"}`:   "four digits",
		`{"year":20166,"name":"Other"}`: "four digits",
	} {
		if rec := patch(body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), says) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	after, err := srv.Store.GetSeries("srs")
	if err != nil || after.Name != before.Name || after.Year != 2016 || after.Publisher != before.Publisher {
		t.Errorf("changed: %+v %v", after, err)
	}
	if id, ok, _ := srv.Store.NextWritebackJob(); ok {
		t.Errorf("%s is to be written", id)
	}

	if rec := patch(`{"year":0,"name":" Night Courier "}`); rec.Code != http.StatusNoContent {
		t.Fatalf("emptying the year: %d %s", rec.Code, rec.Body)
	}
	if s, _ := srv.Store.GetSeries("srs"); s.Year != 0 || s.Name != "Night Courier" {
		t.Errorf("emptied: %+v", s)
	}
}

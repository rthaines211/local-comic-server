package server

import (
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// A hidden series isn't named by anything a device or a reader asks for, and all of
// it is back once it is shown again.
func TestHiddenSeriesIsNowhere(t *testing.T) {
	srv := ruledLibraryFixture(t)
	st := srv.Store
	if err := st.UpsertSeriesEnrichment(store.SeriesEnrichment{SeriesID: "saga", Status: "pending_review", Creators: `[{"id":7,"name":"Fiona Staples","role":"artist"}]`}); err != nil {
		t.Fatal(err)
	}
	var made struct{ ID int }
	askJSON(t, srv, "POST", "/collections", `{"name":"Mine"}`, &made)
	askJSON(t, srv, "POST", fmt.Sprintf("/collections/%d/series", made.ID), `{"series_id":"saga"}`, nil)
	askJSON(t, srv, "PUT", "/queues/q", `{"name":"Next","series_ids":["saga","batman"]}`, nil)
	askJSON(t, srv, "POST", "/smart-filters", rulesJSON(""), nil)
	askJSON(t, srv, "PUT", "/arcs/a", `{"name":"Order","issue_ids":["saga-1"]}`, nil)
	askJSON(t, srv, "POST", "/reading/sessions", `{"comic_id":"saga-1","series_id":"saga","started_at":"2026-01-02T03:04:05Z","pages_read":9,"duration_s":90}`, nil)

	// /sync has the comics of a reading order by their ids alone, which a device
	// that lacks them takes for comics it doesn't have.
	pages := []string{"/library", "/sync?since=0&with=lists", "/smart-filters/1/series", "/collections", "/queues", "/search?q=saga",
		"/creators", "/reading", "/stats/summary", "/stats/history", "/stats/year", "/now", "/facets/publisher",
		"/opds/series", "/opds/recent", "/opds/reading", "/opds/next-up", "/opds/search?q=saga", "/opds/search/issues?q=saga",
		"/opds/collections/1", "/opds/queues/q", "/opds/arcs"}
	named := func() []string {
		var out []string
		for _, p := range pages {
			w := httptest.NewRecorder()
			srv.NewRouter().ServeHTTP(w, httptest.NewRequest("GET", p, nil))
			if w.Code != 200 {
				t.Errorf("%s: %d %s", p, w.Code, w.Body)
			}
			body := strings.ReplaceAll(w.Body.String(), `"issue_ids":["saga-1"]`, "")
			body = strings.ReplaceAll(body, "q=saga", "")
			body = strings.ReplaceAll(body, "Search: saga", "")
			body = strings.ReplaceAll(body, "Issues: saga", "")
			body = strings.ReplaceAll(body, "search:saga", "")
			body = strings.ReplaceAll(body, "search-issues:saga", "")
			if strings.Contains(strings.ToLower(body), "saga") || strings.Contains(body, "Staples") {
				out = append(out, p)
			}
		}
		return out
	}
	before := named()
	if len(before) < 15 {
		t.Fatalf("only these name it at all: %v", before)
	}
	if code := askJSON(t, srv, "PUT", "/library/hidden", `{"series_ids":["saga"],"hidden":true}`, nil); code != 200 {
		t.Fatal(code)
	}
	if still := named(); len(still) > 0 {
		t.Errorf("still named by %v", still)
	}
	var hidden struct {
		Series []struct {
			ID, Name string
		}
	}
	askJSON(t, srv, "GET", "/library/hidden", "", &hidden)
	if len(hidden.Series) != 1 || hidden.Series[0].Name != "Saga" {
		t.Errorf("hidden: %+v", hidden)
	}
	askJSON(t, srv, "PUT", "/library/hidden", `{"series_ids":["saga"],"hidden":false}`, nil)
	if after := named(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("named by %v, and before by %v", after, before)
	}
	for body, want := range map[string]int{
		`{"series_ids":["nobody"],"hidden":true}`: 404,
		`{"series_ids":[],"hidden":true}`:         400,
		`{"series_ids":["saga"]}`:                 400,
	} {
		if code := askJSON(t, srv, "PUT", "/library/hidden", body, nil); code != want {
			t.Errorf("%s: %d, want %d", body, code, want)
		}
	}
}

// Someone who wonders where a comic went hears that it was hidden.
func TestWhyAHiddenComicIsNotListed(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	mustScan(t, srv, root)
	all, err := srv.Store.ListSeries()
	if err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	if err := srv.Store.SetSeriesHidden([]string{all[0].ID}, true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"Saga/Saga 001.cbz", "Saga"} {
		if n := why(t, srv, filepath.Join(root, p)); n.Listed || n.Code != "hidden_series" {
			t.Errorf("%s: %+v", p, n)
		}
	}
}

func TestAnnualIssueByItsName(t *testing.T) {
	for name, want := range map[string]bool{
		"Batman Annual 01.cbz": true, "BATMAN ANNUAL 1 (2016).cbz": true, "Batman Special 1.cbz": true,
		"Giant-Size Batman 1.cbz": true,
		"Batman 001.cbz":          false, "Batman 001 (Digital).cbz": false,
	} {
		if got := isAnnualIssue(store.Issue{Filename: name}, "Batman"); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

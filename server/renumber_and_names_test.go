package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

func patch(t *testing.T, srv *Server, path, body string) {
	t.Helper()
	w := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(w, httptest.NewRequest("PATCH", path, strings.NewReader(body)))
	if w.Code != http.StatusNoContent {
		t.Fatalf("PATCH %s = %d %s", path, w.Code, w.Body)
	}
}

// Task 371, as an app does it.
func TestChangingTheNumberChangesTheTitleAtOnce(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/issues/" {
			fmt.Fprint(w, `{"status_code":1,"number_of_total_results":2,"results":[{"id":12,"issue_number":"12","name":"Twelve"},{"id":13,"issue_number":"13","name":"Thirteen"}]}`)
			return
		}
		fmt.Fprint(w, `{"status_code":1,"results":{"id":7,"name":"Saga","start_year":"2012","count_of_issues":60}}`)
	}))
	defer site.Close()
	srv := newTestServer(t)
	client := comicvine.New("k", t.TempDir())
	client.NoPause()
	client.BaseURL = site.URL
	vine := enrichment.NewWorker(srv.Store, client)
	srv.Admin = &admin.Admin{Store: srv.Store, Vine: vine, ScanState: admin.NewScanState()}
	seedTestComics(t, srv.Store, "saga", []store.Issue{{ID: "c", SeriesID: "saga", Filename: "Saga 012.cbz", Number: "12"}})
	if err := vine.Pick("saga", 7); err != nil {
		t.Fatal(err)
	}
	title := func() string {
		e, err := srv.Store.GetIssueEnrichment("c")
		if err != nil {
			t.Fatal(err)
		}
		return e.Title
	}
	if title() != "Twelve" {
		t.Fatal(title())
	}
	patch(t, srv, "/comics/c/metadata", `{"number":"13"}`)
	if title() != "Thirteen" {
		t.Errorf("title %q", title())
	}
	patch(t, srv, "/comics/c/metadata", `{"number":"12","title":"Mine"}`)
	if title() != "Mine" {
		t.Errorf("typed title %q", title())
	}
}

// Task 366.
func TestTwoTypedNamesAreTwoPeople(t *testing.T) {
	srv := newTestServer(t)
	seedTestComic(t, srv.Store, "a", "a1", "a.cbz")
	seedTestComic(t, srv.Store, "b", "b1", "b.cbz")
	patch(t, srv, "/series/a/metadata", `{"writer":"Tom King, Clay Mann"}`)
	putSeriesEnrichmentCreators(t, srv, "b", // as older versions kept it
		`[{"name":"Tom King, Mitch Gerads","role":"writer"},{"name":"John Romita, Jr.","role":"penciller"},{"id":9,"name":"Studio A, B","role":"writer"}]`)
	w := httptest.NewRecorder()
	srv.HandleCreatorsList(w, httptest.NewRequest("GET", "/creators", nil))
	var list []CreatorListEntry
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range list {
		names = append(names, fmt.Sprintf("%s:%d", c.Name, len(c.SeriesIds)))
	}
	slices.Sort(names)
	want := []string{"Clay Mann:1", "John Romita, Jr.:1", "Mitch Gerads:1", "Studio A, B:1", "Tom King:2"}
	if !slices.Equal(names, want) {
		t.Errorf("%q, want %q", names, want)
	}
}

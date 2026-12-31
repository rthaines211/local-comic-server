package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func TestSmartFilterCRUDEndpoints(t *testing.T) {
	srv := newTestServer(t)

	// Create
	body := `{"name":"Unread Big","icon":"filter_list","color":"#64B5F6","conditions":[{"field":"status","op":"eq","value":"unread"},{"field":"issue_count","op":"gte","value":"5"}]}`
	req := httptest.NewRequest("POST", "/smart-filters", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	srv.HandleCreateSmartFilter(w, req)
	if w.Code != 201 {
		t.Fatalf("POST: got %d, body: %s", w.Code, w.Body.String())
	}
	var created map[string]int64
	json.NewDecoder(w.Body).Decode(&created)
	sfID := strconv.FormatInt(created["id"], 10)

	// List
	req = httptest.NewRequest("GET", "/smart-filters", nil)
	w = httptest.NewRecorder()
	srv.HandleListSmartFilters(w, req)
	if w.Code != 200 {
		t.Fatalf("GET list: got %d", w.Code)
	}
	var list []json.RawMessage
	json.NewDecoder(w.Body).Decode(&list)
	if len(list) != 1 {
		t.Errorf("list count: got %d, want 1", len(list))
	}

	// Update
	body = `{"name":"Updated","icon":"star","color":"#FF0000","conditions":[{"field":"genre","op":"eq","value":"Horror"}]}`
	req = httptest.NewRequest("PUT", "/smart-filters/"+sfID, bytes.NewBufferString(body))
	req.SetPathValue("id", sfID)
	w = httptest.NewRecorder()
	srv.HandleUpdateSmartFilter(w, req)
	if w.Code != 200 {
		t.Fatalf("PUT: got %d, body: %s", w.Code, w.Body.String())
	}

	// Delete
	req = httptest.NewRequest("DELETE", "/smart-filters/"+sfID, nil)
	req.SetPathValue("id", sfID)
	w = httptest.NewRecorder()
	srv.HandleDeleteSmartFilter(w, req)
	if w.Code != 200 {
		t.Fatalf("DELETE: got %d", w.Code)
	}
}

func TestSmartFilterEvaluation(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)

	body := `{"name":"Sci-Fi","conditions":[{"field":"genre","op":"eq","value":"Sci-Fi"}]}`
	req := httptest.NewRequest("POST", "/smart-filters", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	srv.HandleCreateSmartFilter(w, req)
	var created map[string]int64
	json.NewDecoder(w.Body).Decode(&created)
	sfID := strconv.FormatInt(created["id"], 10)

	req = httptest.NewRequest("GET", "/smart-filters/"+sfID+"/series", nil)
	req.SetPathValue("id", sfID)
	w = httptest.NewRecorder()
	srv.HandleSmartFilterSeries(w, req)
	if w.Code != 200 {
		t.Fatalf("evaluate: got %d, body: %s", w.Code, w.Body.String())
	}
	var result []LibrarySeriesResponse
	json.NewDecoder(w.Body).Decode(&result)
	if len(result) != 2 {
		t.Errorf("sci-fi filter: got %d results, want 2 (saga, xmen)", len(result))
	}
}

func TestSmartFilterEvalIssueCount(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)

	body := `{"name":"Big Series","conditions":[{"field":"issue_count","op":"gte","value":"10"}]}`
	req := httptest.NewRequest("POST", "/smart-filters", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	srv.HandleCreateSmartFilter(w, req)
	var created map[string]int64
	json.NewDecoder(w.Body).Decode(&created)
	sfID := strconv.FormatInt(created["id"], 10)

	req = httptest.NewRequest("GET", "/smart-filters/"+sfID+"/series", nil)
	req.SetPathValue("id", sfID)
	w = httptest.NewRecorder()
	srv.HandleSmartFilterSeries(w, req)
	var result []LibrarySeriesResponse
	json.NewDecoder(w.Body).Decode(&result)
	if len(result) != 2 {
		t.Errorf("issue_count>=10: got %d results, want 2 (batman, saga)", len(result))
	}
}

func TestSmartFilterEvalMultipleConditions(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)

	body := `{"name":"DC Action","conditions":[{"field":"genre","op":"eq","value":"Action"},{"field":"publisher","op":"eq","value":"DC Comics"}]}`
	req := httptest.NewRequest("POST", "/smart-filters", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	srv.HandleCreateSmartFilter(w, req)
	var created map[string]int64
	json.NewDecoder(w.Body).Decode(&created)
	sfID := strconv.FormatInt(created["id"], 10)

	req = httptest.NewRequest("GET", "/smart-filters/"+sfID+"/series", nil)
	req.SetPathValue("id", sfID)
	w = httptest.NewRecorder()
	srv.HandleSmartFilterSeries(w, req)
	var result []LibrarySeriesResponse
	json.NewDecoder(w.Body).Decode(&result)
	if len(result) != 1 || result[0].ID != "batman" {
		t.Errorf("DC Action filter: got %d results, want 1 (batman)", len(result))
	}
}

func TestSmartFilterCreateNameRequired(t *testing.T) {
	srv := newTestServer(t)
	body := `{"conditions":[]}`
	req := httptest.NewRequest("POST", "/smart-filters", bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	srv.HandleCreateSmartFilter(w, req)
	if w.Code != 400 {
		t.Errorf("expected 400 for missing name, got %d", w.Code)
	}
}

// smartList saves a list with one rule and returns the ids it finds, joined.
func smartList(t *testing.T, srv *Server, field, op, value string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"name":       "x",
		"conditions": []map[string]string{{"field": field, "op": op, "value": value}},
	})
	w := httptest.NewRecorder()
	srv.HandleCreateSmartFilter(w, httptest.NewRequest("POST", "/smart-filters", bytes.NewReader(body)))
	var created map[string]int64
	json.NewDecoder(w.Body).Decode(&created)
	id := strconv.FormatInt(created["id"], 10)

	req := httptest.NewRequest("GET", "/smart-filters/"+id+"/series", nil)
	req.SetPathValue("id", id)
	w = httptest.NewRecorder()
	srv.HandleSmartFilterSeries(w, req)
	if w.Code != 200 {
		t.Fatalf("%s %s %q: got %d, body: %s", field, op, value, w.Code, w.Body.String())
	}
	var found []LibrarySeriesResponse
	json.NewDecoder(w.Body).Decode(&found)
	ids := make([]string, len(found))
	for i, f := range found {
		ids[i] = f.ID
	}
	return strings.Join(ids, " ")
}

type smartListCase struct{ field, op, value, want string }

func checkSmartLists(t *testing.T, srv *Server, cases []smartListCase) {
	t.Helper()
	for _, c := range cases {
		if got := smartList(t, srv, c.field, c.op, c.value); got != c.want {
			t.Errorf("%s %s %q: got %q, want %q", c.field, c.op, c.value, got, c.want)
		}
		// What /sync sends for the same list.
		lists, err := srv.Store.ListSmartFilters()
		if err != nil || len(lists) == 0 {
			t.Fatalf("%v, %d lists", err, len(lists))
		}
		last := lists[len(lists)-1]
		synced, err := srv.smartListSeries([]store.SmartFilter{last})
		if got := strings.Join(synced[last.ID], " "); err != nil || got != c.want {
			t.Errorf("synced %s %s %q: got %q, want %q (%v)", c.field, c.op, c.value, got, c.want, err)
		}
	}
}

func TestSmartFilterGenreContains(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)
	checkSmartLists(t, srv, []smartListCase{
		{"genre", "contains", "Sci", "saga xmen"},
		{"genre", "contains", "hero", "batman xmen"},
		{"genre", "contains", "western", ""},
		{"genre", "eq", "sci-fi", "saga xmen"},
		{"genre", "eq", "Sci", ""},
		{"genre", "neq", "Sci-Fi", "batman"},
	})
}

func TestSmartFilterDateAdded(t *testing.T) {
	srv := newTestServer(t)
	now := time.Now()
	for _, s := range []store.Series{
		{ID: "old", Name: "Old", IssueCount: 1, CreatedAt: now.AddDate(-3, 0, 0)},
		{ID: "new", Name: "New", IssueCount: 1, CreatedAt: now.AddDate(0, 0, -2)},
		{ID: "unknown", Name: "Unknown", IssueCount: 1, CreatedAt: time.Unix(0, 0)},
	} {
		s.FolderPath = t.TempDir()
		if err := srv.Store.UpsertSeries(s); err != nil {
			t.Fatal(err)
		}
		// A later scan finds another issue, which touches the series now.
		s.IssueCount = 2
		if err := srv.Store.UpsertSeries(s); err != nil {
			t.Fatal(err)
		}
	}
	checkSmartLists(t, srv, []smartListCase{
		{"date_added", "within_days", "7", "new"},
		{"date_added", "within_days", "1", ""},
		{"date_added", "within_days", "2000", "new old"},
	})
}

func TestSmartFilterPeople(t *testing.T) {
	srv := newTestServer(t)
	for _, s := range []store.Series{
		{ID: "alone", Name: "Alone", Writer: "Tom King"},
		{ID: "both", Name: "Both", Writer: "Scott Snyder [123], Tom King [40724]", Penciller: "Greg Capullo, Jock"},
		{ID: "matched", Name: "Matched"},
		{ID: "other", Name: "Other", Writer: "Tom Kingsley", Penciller: "Jock"},
	} {
		s.FolderPath, s.IssueCount = t.TempDir(), 1
		if err := srv.Store.UpsertSeries(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{
		SeriesID: "matched", Status: "confirmed",
		Creators: `[{"id":1,"name":"Tom King","role":"writer"},{"id":2,"name":"Jock","role":"penciler"}]`,
	}); err != nil {
		t.Fatal(err)
	}
	checkSmartLists(t, srv, []smartListCase{
		{"writer", "eq", "tom king", "alone both matched"},
		{"writer", "neq", "Tom King", "other"},
		{"writer", "contains", "king", "alone both matched other"},
		{"penciller", "eq", "Jock", "both matched other"},
		// A list saved before with the whole line in it.
		{"writer", "eq", "Scott Snyder [123], Tom King [40724]", "both"},
		{"penciller", "eq", "Greg Capullo, Jock", "both"},
		{"penciller", "contains", "Capullo, J", "both"},
	})
}

func TestSmartFilterStatus(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)
	if err := srv.Store.UpsertSeries(store.Series{ID: "done", Name: "Done", FolderPath: t.TempDir(), IssueCount: 1}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.ReplaceIssues("done", []store.Issue{{ID: "d1", SeriesID: "done", Filename: "Done 001.cbz"}}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.UpsertProgress(store.Progress{ComicID: "d1", CurrentPage: 5, TotalPages: 5}); err != nil {
		t.Fatal(err)
	}
	checkSmartLists(t, srv, []smartListCase{
		{"status", "eq", "completed", "done"},
		{"status", "eq", "unread", "batman saga xmen"},
		// Typed by hand in an older editor.
		{"status", "eq", "Read", "done"},
		{"status", "eq", " Unread", "batman saga xmen"},
		{"status", "eq", "In Progress", ""},
		{"status", "neq", "read", "batman saga xmen"},
	})
}

func TestSmartFilterUnknownYear(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)
	if err := srv.Store.UpsertSeries(store.Series{ID: "when", Name: "When", FolderPath: t.TempDir(), IssueCount: 1}); err != nil {
		t.Fatal(err)
	}
	checkSmartLists(t, srv, []smartListCase{
		{"year", "lt", "2015", "saga"},
		{"year", "lte", "2016", "batman saga"},
		{"year", "eq", "0", ""},
		{"year", "neq", "2012", "batman xmen"},
		{"year", "gt", "2012", "batman xmen"},
	})
}

// A half read first comic makes a series In Progress, as in the app's sidebar,
// and the answer says so, with all a series' cover and menu need.
func TestSmartFilterStartedSeries(t *testing.T) {
	srv := newTestServer(t)
	added := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	for id, page := range map[string]int{"half": 3, "opened": 0, "none": -1} {
		if err := srv.Store.UpsertSeries(store.Series{ID: id, Name: id, FolderPath: t.TempDir(), IssueCount: 2, CreatedAt: added}); err != nil {
			t.Fatal(err)
		}
		if err := srv.Store.ReplaceIssues(id, []store.Issue{
			{ID: id + "1", SeriesID: id, Filename: "1.cbz"}, {ID: id + "2", SeriesID: id, Filename: "2.cbz"},
		}); err != nil {
			t.Fatal(err)
		}
		if page < 0 {
			continue
		}
		if err := srv.Store.UpsertProgress(store.Progress{ComicID: id + "1", CurrentPage: page, TotalPages: 20}); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{SeriesID: "half", Status: "confirmed", StartYear: 2016}); err != nil {
		t.Fatal(err)
	}
	checkSmartLists(t, srv, []smartListCase{
		{"status", "eq", "in_progress", "half"},
		{"status", "eq", "unread", "none opened"},
		{"status", "neq", "unread", "half"},
	})

	req := httptest.NewRequest("GET", "/smart-filters/1/series", nil)
	req.SetPathValue("id", "1")
	w := httptest.NewRecorder()
	srv.HandleSmartFilterSeries(w, req)
	var got []LibrarySeriesResponse
	json.NewDecoder(w.Body).Decode(&got)
	if len(got) != 1 {
		t.Fatalf("got %s", w.Body)
	}
	if s := got[0]; !s.Started || s.EnrichmentStatus != "confirmed" || s.StartYear != 2016 || s.CreatedAt != "2025-03-04T05:06:07Z" {
		t.Errorf("got %+v", s)
	}
}

func TestSmartListAnyOf(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)
	checkSmartLists(t, srv, []smartListCase{
		{"publisher", "any_of", "DC Comics | Marvel", smartList(t, srv, "publisher", "eq", "DC Comics") + " " + smartList(t, srv, "publisher", "eq", "Marvel")},
		{"publisher", "any_of", "dc comics", "batman"},
		{"genre", "any_of", "Sci-Fi|Action", "batman saga xmen"},
		{"publisher", "any_of", " | ", ""},
		{"publisher", "any_of", "", ""},
	})
}

func TestSmartListPreview(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)
	h := srv.NewRouter()
	for body, want := range map[string]string{
		`{"conditions":[{"field":"genre","op":"eq","value":"Sci-Fi"}]}`:                                                 `{"count":2}`,
		`{"conditions":[{"field":"genre","op":"eq","value":"Sci-Fi"},{"field":"publisher","op":"eq","value":"DC"}]}`:    `{"count":0}`,
		`{"conditions":[{"field":"genre","op":"eq","value":"Sci-Fi"},{"field":"issue_count","op":"gte","value":"10"}]}`: `{"count":1}`,
		`{"conditions":[]}`: `{"count":3}`,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/smart-filters/preview", strings.NewReader(body)))
		if got := strings.TrimSpace(w.Body.String()); w.Code != 200 || got != want {
			t.Errorf("%s: got %d %s, want %s", body, w.Code, got, want)
		}
	}
	if lists, err := srv.Store.ListSmartFilters(); err != nil || len(lists) != 0 {
		t.Errorf("a preview saved something: %v, %v", lists, err)
	}
}

// A delete's answer, sent back, restores everything: id, name, color, place,
// rules and series in their order.
func TestDeletedListsComeBack(t *testing.T) {
	srv := newTestServer(t)
	seedLibraryData(t, srv)
	h := srv.NewRouter()
	do := func(method, path, body string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	for _, kind := range []string{"/collections", "/smart-filters"} {
		for _, name := range []string{"A", "B", "C"} {
			do("POST", kind, `{"name":"`+name+`","color":"#4DB6AC","conditions":[{"field":"genre","op":"eq","value":"Sci-Fi"}]}`)
		}
		if kind == "/collections" {
			for _, id := range []string{"xmen", "batman", "saga"} {
				do("POST", kind+"/2/series", `{"series_id":"`+id+`"}`)
			}
		}
		_, before := do("GET", kind, "")
		code, gone := do("DELETE", kind+"/2", "")
		if code != 200 {
			t.Fatalf("%s: delete: %d %s", kind, code, gone)
		}
		if _, now := do("GET", kind, ""); now == before {
			t.Fatalf("%s: nothing was deleted", kind)
		}
		var answer struct{ Deleted json.RawMessage }
		if err := json.Unmarshal([]byte(gone), &answer); err != nil {
			t.Fatal(err)
		}
		// Something new came in between.
		do("POST", kind, `{"name":"D"}`)
		do("DELETE", kind+"/4", "")
		if code, got := do("POST", kind+"/restore", string(answer.Deleted)); code != 200 {
			t.Fatalf("%s: restore: %d %s", kind, code, got)
		}
		_, after := do("GET", kind, "")
		cut := regexp.MustCompile(`"updated_at":"[^"]*"`)
		if b, a := cut.ReplaceAllString(before, ""), cut.ReplaceAllString(after, ""); a != b {
			t.Errorf("%s:\n got %s\nwant %s", kind, a, b)
		}
		if code, _ := do("POST", kind+"/restore", string(answer.Deleted)); code != 409 {
			t.Errorf("%s: a second restore: %d, want 409", kind, code)
		}
		if code, _ := do("POST", kind+"/restore", `{}`); code != 400 {
			t.Errorf("%s: an empty restore: %d, want 400", kind, code)
		}
		if code, got := do("DELETE", kind+"/99", ""); code != 200 {
			t.Errorf("%s: deleting what isn't there: %d %s", kind, code, got)
		}
	}
}

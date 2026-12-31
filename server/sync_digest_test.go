package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func getSync(t *testing.T, srv *Server, query string) (SyncResponse, map[string]any, int) {
	t.Helper()
	w := httptest.NewRecorder()
	srv.HandleSync(w, httptest.NewRequest("GET", "/sync?"+query, nil))
	size := w.Body.Len()
	var resp SyncResponse
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(w.Body.Bytes(), &raw)
	return resp, raw, size
}

func TestSyncWithNothingNewIsSmall(t *testing.T) {
	srv, _ := setupLibraryTest(t)
	var items []store.Progress
	for i := range 10000 {
		items = append(items, store.Progress{ComicID: pathToID(fmt.Sprintf("Some Publisher/Some Series (2016)/Some Series %05d.cbz", i)), CurrentPage: 20, TotalPages: 20})
	}
	if err := srv.Store.BatchUpsertProgress(items); err != nil {
		t.Fatal(err)
	}
	later := fmt.Sprintf("since=%d", time.Now().Add(time.Hour).UnixMilli())
	before, _, _ := getSync(t, srv, later+"&ids=digest")
	_, raw, size := getSync(t, srv, later+"&ids=digest")
	if size >= 1024 {
		t.Errorf("%d bytes", size)
	}
	for _, list := range []string{"series_ids", "progress_ids", "queue_ids", "arc_ids"} {
		if _, ok := raw[list]; ok {
			t.Errorf("%s was sent", list)
		}
	}

	// One removed: only that list's digest changes, and it is the list's.
	if err := srv.Store.BatchDeleteProgress([]string{items[4].ComicID}, nil); err != nil {
		t.Fatal(err)
	}
	after, _, _ := getSync(t, srv, later+"&ids=digest")
	full, _, _ := getSync(t, srv, later)
	if after.Digests.Progress == before.Digests.Progress || after.Digests.Series != before.Digests.Series {
		t.Errorf("before %+v, after %+v", before.Digests, after.Digests)
	}
	if len(full.ProgressIDs) != 9999 || idDigest(full.ProgressIDs) != after.Digests.Progress || idDigest(full.SeriesIDs) != after.Digests.Series {
		t.Errorf("%d ids, digests %+v", len(full.ProgressIDs), after.Digests)
	}
}

// SpinRack deletes everything that isn't in a list it finds empty or missing, so
// one that doesn't ask for digests must get all four, empty ones too.
func TestSyncListsForAppsThatDontAskForDigests(t *testing.T) {
	srv := newTestServer(t)
	_, raw, _ := getSync(t, srv, "since=0")
	for _, list := range []string{"series_ids", "progress_ids", "queue_ids", "arc_ids"} {
		if _, ok := raw[list].([]any); !ok {
			t.Errorf("%s is %v", list, raw[list])
		}
	}
	if _, ok := raw["id_digests"]; ok {
		t.Error("digests nobody asked for")
	}
}

// SpinRack has the same test: change both or neither.
func TestIDDigest(t *testing.T) {
	if got := idDigest([]string{"b", "a_", "aB", "a-"}); got != "3b7c33a23e9db114934db89fe9ec4536" {
		t.Errorf("got %s", got)
	}
	if got := idDigest(nil); got != "e3b0c44298fc1c149afbf4c8996fb924" {
		t.Errorf("none: %s", got)
	}
}

func TestImpossiblePlacesAreRefused(t *testing.T) {
	srv := newTestServer(t)
	srv.AuthOff = true
	router := srv.NewRouter()
	send := func(method, path, body string) (int, string) {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	place := func(id string) string {
		p, err := srv.Store.GetProgress(id)
		if err != nil {
			return "none"
		}
		return fmt.Sprintf("%d/%d", p.CurrentPage, p.TotalPages)
	}
	if code, body := send("PUT", "/reading/c1", `{"current_page":7,"total_pages":20}`); code != 200 {
		t.Fatal(code, body)
	}
	for _, c := range []struct{ method, path, body, says string }{
		{"PUT", "/reading/c1", `{"current_page":-5,"total_pages":20}`, "current_page is -5"},
		{"PUT", "/reading/c1", `{"current_page":0,"total_pages":0}`, "total_pages is 0"},
		{"PUT", "/reading/c1", `{"current_page":0,"total_pages":-3}`, "total_pages is -3"},
		{"PUT", "/reading/c1", `{"current_page":3,"total_pages":20,"read_at":-1}`, "read_at is -1"},
		{"PUT", "/reading/batch", `{"items":[{"comic_id":"c2","current_page":1,"total_pages":1},{"comic_id":"c1","current_page":0,"total_pages":0}]}`, "item 2"},
		{"POST", "/reading/sessions", `{"comic_id":"c1","started_at":"2026-05-01T10:00:00Z","pages_read":-5,"duration_s":60}`, "pages_read is -5"},
		{"POST", "/reading/sessions", `{"comic_id":"c1","started_at":"1970-01-01T10:00:00Z","pages_read":5,"duration_s":60}`, "started_at"},
		{"POST", "/reading/sessions", `{"comic_id":"c1","started_at":"2999-01-01T10:00:00Z","pages_read":5,"duration_s":60}`, "started_at"},
		{"POST", "/reading/sessions", `{"comic_id":"c1","started_at":"2026-05-01T10:00:00Z","pages_read":5,"duration_s":90000}`, "duration_s"},
	} {
		if code, body := send(c.method, c.path, c.body); code != 400 || !strings.Contains(body, c.says) {
			t.Errorf("%s: %d %s", c.body, code, body)
		}
	}
	if place("c1") != "7/20" || place("c2") != "none" {
		t.Errorf("places changed: %s %s", place("c1"), place("c2"))
	}
	if _, n, _ := srv.Store.ListSessions(1, 10); n != 0 {
		t.Errorf("%d sessions", n)
	}
	// Past the end is finished, for a comic that has fewer pages now.
	if code, _ := send("PUT", "/reading/c3", `{"current_page":30,"total_pages":20}`); code != 200 {
		t.Error("past the end:", code)
	}

	// Chapters found in a comic that was never opened come with 0 of 0.
	chapters := `{"current_page":0,"total_pages":0,"chapters":[{"page_num":4,"title":"Two"}]}`
	for id, want := range map[string]string{"c1": "7/20", "new": "0/5"} {
		if code, body := send("PUT", "/reading/"+id, chapters); code != 200 || place(id) != want {
			t.Errorf("chapters of %s: %d %s, place %s", id, code, body, place(id))
		}
		if got, _ := srv.Store.ListChapters(id); len(got) != 1 {
			t.Errorf("chapters of %s: %v", id, got)
		}
	}
}

func TestStreakOverAClockChange(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	for _, first := range []time.Time{time.Date(2026, 10, 29, 21, 0, 0, 0, ny), time.Date(2026, 3, 5, 21, 0, 0, 0, ny)} {
		var days []time.Time
		for i := range 6 {
			days = append(days, first.AddDate(0, 0, i))
		}
		if got := computeStreaks(days, days[5]); got.Current != 6 || got.Longest != 6 {
			t.Errorf("from %s: %+v", first, got)
		}
	}
}

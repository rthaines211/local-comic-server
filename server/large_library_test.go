package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// fillLargeLibrary makes up 10,000 series with 20 comics each, a third of them
// begun or finished, straight into the library file.
func fillLargeLibrary(t *testing.T, srv *Server) {
	t.Helper()
	const series, issues = 10_000, 20
	tx, err := srv.Store.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	do := func(q string, args ...any) {
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	publishers := []string{"DC Comics", "Marvel", "Image", "Dark Horse Comics", ""}
	genres := []string{"Action", "Horror", "Sci-Fi", "Romance"}
	for i := range series {
		id := fmt.Sprintf("series-%05d", i)
		do(`INSERT INTO series (id, name, folder_path, issue_count, cover_path, writer, penciller, publisher, year, created_at)
			VALUES (?, ?, ?, ?, '', ?, ?, ?, ?, datetime('now', ?))`,
			id, fmt.Sprintf("Title %d of %d", i%977, i), fmt.Sprintf("/comics/%s/%s", publishers[i%5], id), issues,
			fmt.Sprintf("Writer %d", i%300), fmt.Sprintf("Artist %d", i%400), publishers[i%5], 1940+i%86, fmt.Sprintf("-%d days", i%900))
		do(`INSERT INTO series_genres (series_id, genre) VALUES (?, ?), (?, 'Superhero')`, id, genres[i%4], id)
		for n := range issues {
			ext := []string{"cbz", "cbz", "cbz", "cbr", "pdf"}[i%5]
			do(`INSERT INTO issues (id, series_id, filename, number, position) VALUES (?, ?, ?, ?, ?)`,
				fmt.Sprintf("%s-%02d", id, n), id, fmt.Sprintf("%s %03d.%s", id, n+1, ext), fmt.Sprint(n+1), n)
			if i%3 == 0 && n <= i%issues {
				do(`INSERT INTO reading_progress (comic_id, current_page, total_pages, updated_at) VALUES (?, ?, 24, datetime('now', ?))`,
					fmt.Sprintf("%s-%02d", id, n), 24-n%2*12, fmt.Sprintf("-%d days", i%400))
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// TestLargeLibrary times what a window or an iPad waits for with 10,000 series
// and 200,000 comics:
//
//	LARGE_LIBRARY=1 go test ./server -run LargeLibrary -v
//
// The limit is twice what it takes on a quiet computer; a query for each series
// goes far over it.
func TestLargeLibrary(t *testing.T) {
	if os.Getenv("LARGE_LIBRARY") == "" {
		t.Skip("only with LARGE_LIBRARY=1")
	}
	srv := newTestServer(t)
	fillLargeLibrary(t, srv)
	lists := map[string]string{
		"unread":          `[{"field":"status","op":"eq","value":"unread"}]`,
		"everything":      `[]`,
		"file type, read": `[{"field":"file_type","op":"eq","value":"cbz"},{"field":"last_read","op":"within_days","value":"60"}]`,
		"three rules":     `[{"field":"publisher","op":"any_of","value":"DC Comics|Image"},{"field":"genre","op":"eq","value":"Superhero"},{"field":"year","op":"gte","value":"1990"}]`,
	}
	for name, rules := range lists {
		w := httptest.NewRecorder()
		srv.HandleCreateSmartFilter(w, httptest.NewRequest("POST", "/smart-filters", strings.NewReader(`{"name":"L","conditions":`+rules+`}`)))
		var made struct{ ID int64 }
		if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil || made.ID == 0 {
			t.Fatalf("%s: %s", name, w.Body)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", fmt.Sprint(made.ID))
		w = httptest.NewRecorder()
		took := timed(func() { srv.HandleSmartFilterSeries(w, r) })
		var got []LibrarySeriesResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) == 0 {
			t.Fatalf("%s: %d %.200s", name, w.Code, w.Body)
		}
		t.Logf("smart list, %s: %d series in %s", name, len(got), took)
		if took > 500*time.Millisecond {
			t.Errorf("smart list, %s: took %s, more than half a second", name, took)
		}
	}
	for path, h := range map[string]func(){
		"/library": func() { srv.HandleListLibrary(httptest.NewRecorder(), httptest.NewRequest("GET", "/library", nil)) },
		"/sync": func() {
			srv.HandleSync(httptest.NewRecorder(), httptest.NewRequest("GET", "/sync?since=0&with=lists", nil))
		},
	} {
		t.Logf("%s: %s", path, timed(h))
	}
}

func timed(do func()) time.Duration {
	at := time.Now()
	do()
	return time.Since(at)
}

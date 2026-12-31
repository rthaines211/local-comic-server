package server

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// tagged writes a CBZ with info as the inside of its ComicInfo.xml.
func tagged(t *testing.T, root, rel, info string) {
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
	fmt.Fprintf(w, "<ComicInfo><Writer>W</Writer>%s</ComicInfo>", info)
	p, _ := zw.Create("page001.jpg")
	p.Write([]byte("not a picture"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// shown is a series' issues as /sync sends them: "title | summary | date".
func shown(t *testing.T, srv *Server, since int64) map[string]string {
	t.Helper()
	var sync SyncResponse
	call(t, srv, "GET", fmt.Sprintf("/sync?since=%d", since), "", &sync)
	out := map[string]string{}
	for _, s := range sync.Series {
		for _, i := range s.Issues {
			out[i.Name] = i.Title + " | " + i.Summary + " | " + i.CoverDate
		}
	}
	return out
}

func wantShown(t *testing.T, got map[string]string, want ...string) {
	t.Helper()
	for i := 0; i < len(want); i += 2 {
		if got[want[i]] != want[i+1] {
			t.Errorf("%s: %q, want %q", want[i], got[want[i]], want[i+1])
		}
	}
}

func TestFirstScanShowsWhatTheFilesSay(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Saga/Saga 001.cbz", "<Title> One </Title><Summary>It begins &amp; ends.</Summary><Year>2012</Year><Month>3</Month><Day>14</Day>")
	tagged(t, root, "Saga/Saga 002.cbz", "<Title>Two</Title><Year>2012</Year><Month>4</Month>")
	tagged(t, root, "Saga/Saga 003.cbz", "")
	addDamaged(t, filepath.Join(root, "Saga"), 1)
	srv := newTestServer(t)
	mustScan(t, srv, root)

	got := shown(t, srv, 0)
	wantShown(t, got, "Saga 001.cbz", "One | It begins & ends. | 2012-03-14", "Saga 002.cbz", "Two |  | 2012-04", "Saga 003.cbz", " |  | ")
	if rec := get(srv.NewRouter(), "/search?q=saga+two"); !strings.Contains(rec.Body.String(), "Saga 002.cbz") {
		t.Errorf("search by title: %s", rec.Body)
	}
	if rec := get(srv.NewRouter(), "/opds/series/saga"); !strings.Contains(rec.Body.String(), "It begins &amp; ends.") {
		t.Errorf("OPDS: %s", rec.Body)
	}

	// Nothing changed: nothing is read or sent again.
	mustExec(t, srv.Store, `UPDATE series SET updated_at = '2001-01-01 00:00:00'`)
	mustExec(t, srv.Store, `UPDATE issue_file_dates SET title = 'as it was' WHERE title = 'Two'`)
	mustScan(t, srv, root)
	if got := shown(t, srv, 1000000000000); len(got) != 0 {
		t.Errorf("sent again: %v", got)
	}
	wantShown(t, shown(t, srv, 0), "Saga 002.cbz", "as it was |  | 2012-04")

	// A file tagged since is read again, and sent.
	tagged(t, root, "Saga/Saga 003.cbz", "<Title>Three at last</Title>")
	mustScan(t, srv, root)
	wantShown(t, shown(t, srv, 1000000000000), "Saga 003.cbz", "Three at last |  | ")
}

// What a person typed wins, then the match, then the file.
func TestTypedAndMatchedDetailsWinOverTheFile(t *testing.T) {
	root := t.TempDir()
	for i := 1; i <= 4; i++ {
		tagged(t, root, fmt.Sprintf("Saga/Saga %03d.cbz", i), "<Title>File</Title><Summary>File says</Summary><Year>2012</Year>")
	}
	srv := newTestServer(t)
	mustScan(t, srv, root)
	id := func(n int) string { return pathToID(fmt.Sprintf("Saga/Saga %03d.cbz", n)) }
	typed, nothing := "Typed", ""
	if err := srv.Store.UpdateIssueMetadata(id(1), store.IssueMetadataPatch{Title: &typed}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.UpdateIssueMetadata(id(2), store.IssueMetadataPatch{Title: &nothing, Summary: &nothing}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.UpsertIssueEnrichment(store.IssueEnrichment{IssueID: id(3), VineID: 3, Title: "Match", CoverDate: "2012-05-16"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"Saga 001.cbz", "Typed | File says | 2012", "Saga 002.cbz", " |  | 2012",
		"Saga 003.cbz", "Match | File says | 2012-05-16", "Saga 004.cbz", "File | File says | 2012"}
	wantShown(t, shown(t, srv, 0), want...)
	if rec := get(srv.NewRouter(), "/search?q=saga+typed"); !strings.Contains(rec.Body.String(), "Saga 001.cbz") {
		t.Errorf("search: %s", rec.Body)
	}

	// Still so after the files change and are read again.
	for i := 1; i <= 2; i++ {
		tagged(t, root, fmt.Sprintf("Saga/Saga %03d.cbz", i), "<Title>File, tagged anew</Title><Summary>File says</Summary><Year>2012</Year>")
	}
	mustScan(t, srv, root)
	wantShown(t, shown(t, srv, 0), want...)

	// What only shows isn't taken for what a match or a person said.
	if e, err := srv.Store.ListIssueEnrichmentForSeries("saga"); err != nil || len(e) != 3 {
		t.Errorf("%v, %v", e, err)
	}
	if src, err := srv.Store.WritebackSource(id(4)); err != nil || src.Title != "" {
		t.Errorf("writeback would write %+v, %v", src, err)
	}
}

func TestReadFileDetailsStopsAndGoesOn(t *testing.T) {
	root := t.TempDir()
	for i := 1; i <= 6; i++ {
		tagged(t, root, fmt.Sprintf("Saga/Saga %03d.cbz", i), fmt.Sprintf("<Title>T%d</Title>", i))
	}
	defer func(d time.Duration) { scanDetailsTime = d }(scanDetailsTime)
	scanDetailsTime = 0
	srv := newTestServer(t)
	mustScan(t, srv, root)
	time.Sleep(time.Millisecond)
	if got := shown(t, srv, 0); got["Saga 006.cbz"] == "T6 |  | " {
		t.Fatal("the scan read everything with no time to")
	}
	asked := 0
	if err := ReadFileDetails(srv.Store, func() bool { asked++; return asked > 3 }); err != nil {
		t.Fatal(err)
	}
	left, err := srv.Store.ListUnreadFiles()
	if err != nil || len(left) != 1 || len(left[0].Issues) < 3 {
		t.Fatalf("left %+v, %v", left, err)
	}
	r := StartDetailsReader(srv.Store, func() bool { return false }, nil, nil)
	defer close(r.wake)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		left, err := srv.Store.ListUnreadFiles()
		if err == nil && len(left) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("still unread: %+v, %v", left, err)
		}
	}
	wantShown(t, shown(t, srv, 0), "Saga 001.cbz", "T1 |  | ", "Saga 006.cbz", "T6 |  | ")
}

// Files that can't be had are neither forgotten nor asked for one by one.
func TestReadFileDetailsOfFilesThatAreAway(t *testing.T) {
	root := t.TempDir()
	for i := 1; i <= 9; i++ {
		tagged(t, root, fmt.Sprintf("Saga/Saga %03d.cbz", i), "<Title>T</Title>")
	}
	srv := newTestServer(t)
	mustScan(t, srv, root)
	mustExec(t, srv.Store, `DELETE FROM issue_file_dates`)
	os.Rename(filepath.Join(root, "Saga"), filepath.Join(root, "away"))
	if err := ReadFileDetails(srv.Store, func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	os.Rename(filepath.Join(root, "away"), filepath.Join(root, "Saga"))
	mustScan(t, srv, root)
	wantShown(t, shown(t, srv, 0), "Saga 009.cbz", "T |  | ")
}

// Odd files: another text encoding, and one field that makes no sense.
func TestScanReadsOddDetails(t *testing.T) {
	root := t.TempDir()
	tagged(t, root, "Saga/Saga 001.cbz", "<Title>One</Title><Summary>Caf\xe9 & bar</Summary><Year>2012</Year><Month>May</Month>")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	wantShown(t, shown(t, srv, 0), "Saga 001.cbz", "One | Café & bar | 2012")
}

func TestFileDetailsDate(t *testing.T) {
	for _, c := range []struct {
		y, m, d int
		want    string
	}{{2012, 3, 14, "2012-03-14"}, {2012, 3, 0, "2012-03"}, {2012, 0, 5, "2012"}, {2012, 13, 1, "2012"},
		{2012, 6, 31, "2012-06"}, {2012, 2, 29, "2012-02-29"}, {0, 3, 1, ""}, {-1, -1, -1, ""}, {12, 1, 1, ""}} {
		if got := fileDetails(&metadata.ComicInfo{Year: c.y, Month: c.m, Day: c.d}).Date; got != c.want {
			t.Errorf("%d %d %d = %q, want %q", c.y, c.m, c.d, got, c.want)
		}
	}
}

// Task 21, whole: a scan, a match, issue 6 in the folder, another scan, and the
// title and date of issue 6 from ComicVine. ComicVine is a stand-in server.
func TestIssueAddedToAMatchedSeriesGetsItsDetails(t *testing.T) {
	var issues atomic.Int64 // the scan and the worker ask while the test goes on
	issues.Store(5)
	vine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last := int(issues.Load())
		volume := map[string]any{"id": 49019, "name": "Saga", "start_year": "2012", "count_of_issues": last}
		var results any = volume
		switch {
		case strings.HasPrefix(r.URL.Path, "/search"):
			results = []any{volume}
		case strings.HasPrefix(r.URL.Path, "/issues"):
			var list []any
			for i := 1; i <= last; i++ {
				list = append(list, map[string]any{"id": 100 + i, "issue_number": fmt.Sprint(i),
					"name": fmt.Sprintf("Chapter %d", i), "description": "<p>What happens.</p>", "cover_date": fmt.Sprintf("2012-%02d-14", i+2)})
			}
			results = list
		}
		json.NewEncoder(w).Encode(map[string]any{"status_code": 1, "number_of_total_results": 1, "results": results})
	}))
	defer vine.Close()

	root := t.TempDir()
	for i := 1; i <= 5; i++ {
		tagged(t, root, fmt.Sprintf("Saga (2012)/Saga %03d.cbz", i), "")
	}
	srv := newTestServer(t)
	client := comicvine.New("key", t.TempDir())
	client.NoPause()
	client.BaseURL = vine.URL
	worker := enrichment.NewWorker(srv.Store, client)
	worker.Start()
	defer worker.Stop()
	until := func(file, want string) {
		t.Helper()
		var got string
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if got = shown(t, srv, 0)[file]; got == want {
				return
			}
		}
		t.Fatalf("%s: %q, want %q", file, got, want)
	}

	mustScan(t, srv, root)
	worker.Kick()
	until("Saga 005.cbz", "Chapter 5 | What happens. | 2012-07-14")

	issues.Store(6)
	tagged(t, root, "Saga (2012)/Saga 006.cbz", "<Title>From the file</Title>")
	mustScan(t, srv, root)
	wantShown(t, shown(t, srv, 0), "Saga 006.cbz", "From the file |  | ")
	worker.Kick()
	until("Saga 006.cbz", "Chapter 6 | What happens. | 2012-08-14")
}

// Task 319, whole: a comic ComicTagger tagged, in a folder whose name says
// nothing, from the disk to the match. The worker is as main.go sets it up.
func TestATaggedComicInAnOddFolderIsMatched(t *testing.T) {
	var searched atomic.Bool
	vine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		volume := map[string]any{"id": 49019, "name": "Saga", "start_year": "2012", "count_of_issues": 66}
		var results any = []any{}
		switch r.URL.Path {
		case "/search/":
			searched.Store(true)
		case "/issue/4000-317966/":
			results = map[string]any{"id": 317966, "volume": volume}
		case "/volume/4050-49019/":
			results = volume
		case "/issues/":
			results = []any{map[string]any{"id": 317966, "issue_number": "1", "name": "Chapter One", "cover_date": "2012-03-14"}}
		}
		json.NewEncoder(w).Encode(map[string]any{"status_code": 1, "number_of_total_results": 1, "results": results})
	}))
	defer vine.Close()

	root := t.TempDir()
	tagged(t, root, "from old laptop/from old laptop 001.cbz",
		"<Notes>Tagged with ComicTagger 1.6.0 using info from Comic Vine on 2024-05-01 10:00:00.  [Issue ID 317966]</Notes>")
	srv := newTestServer(t)
	client := comicvine.New("key", t.TempDir())
	client.NoPause()
	client.BaseURL = vine.URL
	worker := enrichment.NewWorker(srv.Store, client)
	details := StartDetailsReader(srv.Store, func() bool { return false }, nil, worker.Kick)
	var scanned atomic.Bool
	scanned.Store(true)
	worker.Reading = func() bool { return scanned.Load() || details.Busy() }
	details.Wake()
	worker.Start()
	defer worker.Stop()
	mustScan(t, srv, root)
	details.Wake()
	scanned.Store(false)
	worker.Kick()

	var got string
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if got = shown(t, srv, 0)["from old laptop 001.cbz"]; got == "Chapter One |  | 2012-03-14" {
			if searched.Load() {
				t.Error("it searched for the folder's name first")
			}
			return
		}
	}
	t.Fatalf("%q", got)
}

// A device that never opened a comic doesn't know how many pages it has.
func TestPageCountOfUnopenedAndMarkedComics(t *testing.T) {
	root := t.TempDir()
	addPages(t, filepath.Join(root, "Saga/Saga 001.cbz"), 5, "<ComicInfo><PageCount>40</PageCount></ComicInfo>")
	addPages(t, filepath.Join(root, "Saga/Saga 002.cbz"), 7, "")
	addDamaged(t, filepath.Join(root, "Saga"), 1)
	srv := newTestServer(t)
	mustScan(t, srv, root)

	issues := func(since int64) map[string]IssueResponse {
		var sync SyncResponse
		call(t, srv, "GET", fmt.Sprintf("/sync?since=%d", since), "", &sync)
		out := map[string]IssueResponse{}
		for _, s := range sync.Series {
			for _, i := range s.Issues {
				out[i.Name] = i
			}
		}
		return out
	}
	got := issues(0)
	for name, i := range got {
		want := map[string]int{"Saga 001.cbz": 5, "Saga 002.cbz": 7}[name]
		if i.FilePages != want || i.TotalPages != nil {
			t.Errorf("%s: %d pages, want %d", name, i.FilePages, want)
		}
	}
	one, two := got["Saga 001.cbz"].ID, got["Saga 002.cbz"].ID
	call(t, srv, "PUT", "/reading/batch", `{"items":[{"comic_id":"`+one+`","current_page":1,"total_pages":1}]}`, nil)
	call(t, srv, "PUT", "/reading/"+two, `{"current_page":1,"total_pages":1}`, nil)
	for name, want := range map[string]int{"Saga 001.cbz": 5, "Saga 002.cbz": 7} {
		if i := issues(0)[name]; i.Status != "completed" || *i.TotalPages != want || *i.CurrentPage != want {
			t.Errorf("%s: %s, %d of %d", name, i.Status, *i.CurrentPage, *i.TotalPages)
		}
	}
	// A place in a comic is left as it came.
	call(t, srv, "PUT", "/reading/"+two, `{"current_page":1,"total_pages":7}`, nil)
	if i := issues(0)["Saga 002.cbz"]; i.Status != "in_progress" || *i.CurrentPage != 1 {
		t.Errorf("%s at %d", i.Status, *i.CurrentPage)
	}
}

package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// aged is addComic for a file last changed in year.
func aged(t *testing.T, root, rel string, year int) {
	t.Helper()
	addComic(t, root, rel, rel)
	at := time.Date(year, 5, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(root, rel), at, at); err != nil {
		t.Fatal(err)
	}
}

// arrived gives, from /sync, the year each series came, and the comics with a
// day of their own.
func arrived(t *testing.T, srv *Server) (series map[string]int, comics map[string]bool) {
	t.Helper()
	w := httptest.NewRecorder()
	srv.HandleSync(w, httptest.NewRequest("GET", "/sync?since=0", nil))
	var got SyncResponse
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	series, comics = map[string]int{}, map[string]bool{}
	for _, s := range got.Series {
		at, err := time.Parse(time.RFC3339, s.CreatedAt)
		if err != nil {
			t.Fatal(err)
		}
		series[s.Name] = at.Year()
		for _, i := range s.Issues {
			if i.AddedAt == "" {
				continue
			}
			if at, err := time.Parse(time.RFC3339, i.AddedAt); err != nil || time.Since(at) > time.Hour || time.Since(at) < 0 {
				t.Errorf("%s was added at %q", i.Name, i.AddedAt)
			}
			comics[i.Name] = true
		}
	}
	return series, comics
}

func wantArrived(t *testing.T, srv *Server, series map[string]int, comics ...string) {
	t.Helper()
	gotSeries, gotComics := arrived(t, srv)
	if len(gotSeries) != len(series) {
		t.Errorf("series: %v, want %v", gotSeries, series)
	}
	for name, year := range series {
		if gotSeries[name] != year {
			t.Errorf("%s came in %d, want %d", name, gotSeries[name], year)
		}
	}
	if len(gotComics) != len(comics) {
		t.Errorf("new comics: %v, want %v", gotComics, comics)
	}
	for _, c := range comics {
		if !gotComics[c] {
			t.Errorf("%s isn't new", c)
		}
	}
}

func scanFor(t *testing.T, srv *Server, root string) {
	t.Helper()
	if err := ScanLibrary([]string{root}, srv.Store, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestWhatIsNewInTheLibrary(t *testing.T) {
	srv, root, now := newTestServer(t), t.TempDir(), time.Now().Year()
	scanFor(t, srv, root) // nothing there yet: the next one is the first

	aged(t, root, "Saga/Saga 001.cbz", 2012)
	aged(t, root, "Bone/Bone 001.cbz", now+40) // a wrong clock
	scanFor(t, srv, root)
	wantArrived(t, srv, map[string]int{"Saga": 2012, "Bone": now})

	aged(t, root, "Akira/Akira 001.cbz", 2015)
	aged(t, root, "Saga/Saga 002.cbz", 2012)
	scanFor(t, srv, root)
	want := map[string]int{"Saga": 2012, "Bone": now, "Akira": now}
	wantArrived(t, srv, want, "Akira 001.cbz", "Saga 002.cbz")

	// Another name, folder or copy of a comic isn't a new comic.
	move(t, root, "Saga/Saga 001.cbz", "Saga/Saga 001 (2012).cbz")
	move(t, root, "Akira", "Akira (1988)")
	scanFor(t, srv, root)
	want = map[string]int{"Saga": 2012, "Bone": now, "Akira (1988)": now}
	wantArrived(t, srv, want, "Akira 001.cbz", "Saga 002.cbz")

	os.Remove(filepath.Join(root, "Saga/Saga 001 (2012).cbz"))
	addComic(t, root, "Saga/Saga 001 (better scan).cbz", "quite another size than it was before")
	scanFor(t, srv, root)
	wantArrived(t, srv, want, "Akira 001.cbz", "Saga 002.cbz")

	// Away for a scan, and back.
	aside := t.TempDir()
	for _, f := range []string{"Saga/Saga 002.cbz", "Bone/Bone 001.cbz"} {
		os.Rename(filepath.Join(root, f), filepath.Join(aside, filepath.Base(f)))
	}
	scanFor(t, srv, root)
	for _, f := range []string{"Saga/Saga 002.cbz", "Bone/Bone 001.cbz"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o755)
		os.Rename(filepath.Join(aside, filepath.Base(f)), filepath.Join(root, f))
	}
	scanFor(t, srv, root)
	wantArrived(t, srv, want, "Akira 001.cbz", "Saga 002.cbz")
}

func TestComicsMovedToAnotherFolderAreNotNew(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	aged(t, root, "Mix/Saga 001.cbz", 2012)
	aged(t, root, "Mix/Saga 002.cbz", 2013)
	scanFor(t, srv, root)
	move(t, root, "Mix/Saga 002.cbz", "Elsewhere/Other 002.cbz")
	scanFor(t, srv, root)
	wantArrived(t, srv, map[string]int{"Mix": 2012, "Elsewhere": 2012})
}

func TestFolderThatGetsCompanyKeepsItsDay(t *testing.T) {
	srv, root, now := newTestServer(t), t.TempDir(), time.Now().Year()
	for _, n := range []string{"001", "002", "003"} {
		aged(t, root, "Comics/Saga "+n+".cbz", 2012)
	}
	scanFor(t, srv, root)
	for _, n := range []string{"001", "002", "003"} {
		aged(t, root, "Comics/Bone "+n+".cbz", 1995)
	}
	scanFor(t, srv, root)
	wantArrived(t, srv, map[string]int{"Saga": 2012, "Bone": now}, "Bone 001.cbz", "Bone 002.cbz", "Bone 003.cbz")
}

func TestAnnualIsNewInItsSeries(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	aged(t, root, "Saga/Saga 001.cbz", 2012)
	scanFor(t, srv, root)
	aged(t, root, "Saga Annual/Saga Annual 001.cbz", 2013)
	scanFor(t, srv, root)
	wantArrived(t, srv, map[string]int{"Saga": 2012}, "Saga Annual 001.cbz")
}

func TestSmartListsReadWhatTheLibraryShows(t *testing.T) {
	srv := newTestServer(t)
	for _, s := range []store.Series{
		{ID: "matched", Name: "Matched", Writer: "Old Writer", Penciller: "Old Artist", Publisher: "Old", Year: 1990},
		{ID: "plain", Name: "Plain", Writer: "Old Writer", Penciller: "Old Artist", Publisher: "Old", Year: 1990},
	} {
		s.FolderPath, s.IssueCount = t.TempDir(), 1
		if err := srv.Store.UpsertSeries(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := srv.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{
		SeriesID: "matched", Status: "confirmed", Publisher: "Image Comics", StartYear: 2012,
		Creators: `[{"id":1,"name":"New Writer","role":"writer"},{"id":2,"name":"New Artist","role":"artist"}]`,
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ field, query, value string }{
		{"writer", "writer", "Old Writer"}, {"writer", "writer", "New Writer"},
		{"penciller", "penciller", "Old Artist"}, {"penciller", "penciller", "New Artist"},
		{"publisher", "publisher", "Old"}, {"publisher", "publisher", "Image Comics"},
		{"year", "year_max", "1990"}, {"year", "year_min", "2012"},
	} {
		req := httptest.NewRequest("GET", "/library", nil)
		q := req.URL.Query()
		q.Set(c.query, c.value)
		req.URL.RawQuery = q.Encode()
		w := httptest.NewRecorder()
		srv.HandleListLibrary(w, req)
		var shown []LibrarySeriesResponse
		json.NewDecoder(w.Body).Decode(&shown)
		if len(shown) != 1 {
			t.Fatalf("%s %s: the Library shows %d", c.field, c.value, len(shown))
		}
		if got := smartList(t, srv, c.field, "eq", c.value); got != shown[0].ID {
			t.Errorf("%s is %s: the list has %q, the Library %q", c.field, c.value, got, shown[0].ID)
		}
	}
}

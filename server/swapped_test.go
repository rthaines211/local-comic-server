package server

import (
	"encoding/json"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func colorComic(t *testing.T, path, title string, pages int, c color.Color) {
	t.Helper()
	files := []any{"ComicInfo.xml", []byte("<ComicInfo><Title>" + title + "</Title></ComicInfo>")}
	for i := range pages {
		files = append(files, string(rune('a'+i))+".jpg", picture(t, 400, 600, c))
	}
	writeZipOf(t, path, files...)
}

// Tasks 113 and 815: a comic swapped for another copy, with an older date, shows
// that copy at once, without a scan.
func TestSwappedComic(t *testing.T) {
	srv, root := coverServer(t)
	path := filepath.Join(root, "Saga", "Saga 001.cbz")
	colorComic(t, path, "Old", 5, red)
	colorComic(t, filepath.Join(root, "Saga", "Saga 002.cbz"), "Two", 2, red)
	mustScan(t, srv, root)
	keeper(t, srv)
	h := srv.NewRouter()
	id := pathToID("Saga/Saga 001.cbz")
	series := func() string { return get(h, "/library/saga").Body.String() }
	if !strings.Contains(series(), `"Old"`) {
		t.Fatalf("series: %s", series())
	}
	for _, url := range []string{"/cover", "/pages/1/thumbnail", "/pages/1"} {
		if got := shows(t, get(h, "/comics/"+id+url).Body.Bytes()); !strings.HasPrefix(got, "red") {
			t.Fatalf("%s: %s", url, got)
		}
	}
	for comic, place := range map[string][2]int{id: {4, 5}, pathToID("Saga/Saga 002.cbz"): {2, 2}} {
		if err := srv.Store.UpsertProgress(store.Progress{ComicID: comic, CurrentPage: place[0], TotalPages: place[1]}); err != nil {
			t.Fatal(err)
		}
	}
	tag := get(h, "/comics/"+id+"/pages/1").Header().Get("ETag")

	colorComic(t, path, "New", 3, blue)
	old := time.Now().Add(-1000 * time.Hour)
	os.Chtimes(path, old, old)

	for _, url := range []string{"/cover", "/pages/1/thumbnail", "/pages/1"} {
		if got := shows(t, get(h, "/comics/"+id+url).Body.Bytes()); !strings.HasPrefix(got, "blue") {
			t.Errorf("%s: %s", url, got)
		}
	}
	req := httptest.NewRequest("GET", "/comics/"+id+"/pages/1", nil)
	req.Header.Set("If-None-Match", tag)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Errorf("a device with the old page got %d", rec.Code)
	}
	var info struct {
		Title     string `json:"title"`
		PageCount int    `json:"page_count"`
	}
	json.Unmarshal(get(h, "/comics/"+id+"/info").Body.Bytes(), &info)
	if info.Title != "New" || info.PageCount != 3 {
		t.Errorf("info: %+v", info)
	}
	eventually(t, "the series shows the new title", func() bool { return strings.Contains(series(), `"New"`) })
	eventually(t, "done", func() bool { _, busy := srv.swaps.Load(id); return !busy })
	wantCover(t, srv, "/library/saga/cover", "blue 400x600")

	// The place that isn't there any more is the last page now.
	if p, err := srv.Store.GetProgress(id); err != nil || p.CurrentPage != 2 || p.TotalPages != 3 {
		t.Errorf("place: %+v %v", p, err)
	}
	get(h, "/comics/"+pathToID("Saga/Saga 002.cbz")+"/info")
	if p, _ := srv.Store.GetProgress(pathToID("Saga/Saga 002.cbz")); p.CurrentPage != 2 || p.TotalPages != 2 {
		t.Errorf("a finished one: %+v", p)
	}
}

// The same when a scan finds it first.
func TestSwappedBeforeAScan(t *testing.T) {
	srv, root := coverServer(t)
	path := filepath.Join(root, "Saga", "Saga 001.cbz")
	colorComic(t, path, "Old", 5, red)
	mustScan(t, srv, root)
	id := pathToID("Saga/Saga 001.cbz")
	for place, want := range map[[2]int]string{{4, 5}: "2/3", {1, 5}: "1/5", {5, 5}: "5/5"} {
		srv.Store.UpsertProgress(store.Progress{ComicID: id, CurrentPage: place[0], TotalPages: place[1]})
		colorComic(t, path, "Old", 5, red)
		mustScan(t, srv, root)
		colorComic(t, path, "New", 3, blue)
		mustScan(t, srv, root)
		if got := placeOf(t, srv.Store, id); got != want {
			t.Errorf("%v: %s, want %s", place, got, want)
		}
	}
}

// A copy that can't be opened leaves the old cover.
func TestSwappedForBadCopy(t *testing.T) {
	srv, root := coverServer(t)
	path := filepath.Join(root, "Saga", "Saga 001.cbz")
	colorComic(t, path, "Old", 2, red)
	mustScan(t, srv, root)
	id := pathToID("Saga/Saga 001.cbz")
	wantCover(t, srv, "/comics/"+id+"/cover", "red 400x600")
	os.WriteFile(path, []byte("half a file"), 0o644)
	wantCover(t, srv, "/comics/"+id+"/cover", "red 400x600")
	if rec := get(srv.NewRouter(), "/comics/"+id+"/cover"); rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("a device keeps it: %v", rec.Header())
	}
}

// Task 824.
func TestSwappedCBR(t *testing.T) {
	srv, root := coverServer(t)
	archive.SetCBRCacheDir(t.TempDir())
	t.Cleanup(func() { archive.SetCBRCacheDir("") })
	path := filepath.Join(root, "Saga", "Saga 001.cbr")
	os.MkdirAll(filepath.Dir(path), 0o755)
	data, err := os.ReadFile("../archive/testdata/rar5.cbr")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, data, 0o644)
	h := srv.NewRouter()
	url := "/comics/" + pathToID("Saga/Saga 001.cbr") + "/pages/0"
	before := get(h, url)
	colorComic(t, path, "New", 2, blue) // a zip called .cbr is unpacked too
	old := time.Now().Add(-1000 * time.Hour)
	os.Chtimes(path, old, old)
	after := get(h, url)
	if before.Code != 200 || after.Code != 200 || !strings.HasPrefix(shows(t, after.Body.Bytes()), "blue") {
		t.Errorf("%d, then %d", before.Code, after.Code)
	}
}

func TestDevicesAskAgain(t *testing.T) {
	srv, root := coverServer(t)
	colorComic(t, filepath.Join(root, "Saga", "Saga 001.cbz"), "", 2, red)
	h := srv.NewRouter()
	base := "/comics/" + pathToID("Saga/Saga 001.cbz")
	for _, url := range []string{"/pages/0", "/pages/0/thumbnail", "/cover"} {
		first := get(h, base+url) // made now
		again := get(h, base+url) // as saved
		tag := first.Header().Get("ETag")
		if tag == "" || again.Header().Get("ETag") != tag {
			t.Errorf("%s: %q, then %q", url, tag, again.Header().Get("ETag"))
		}
		req := httptest.NewRequest("GET", base+url, nil)
		req.Header.Set("If-None-Match", tag)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
			t.Errorf("%s: %d", url, rec.Code)
		}
	}
	if rec := get(h, base+"/pages/9"); rec.Code != 404 || rec.Header().Get("ETag")+rec.Header().Get("Cache-Control") != "" {
		t.Errorf("no such page: %d %v", rec.Code, rec.Header())
	}
}

// Task 818.
func TestCoverOfLongNames(t *testing.T) {
	srv, root := coverServer(t)
	series := strings.Repeat("進撃の巨人", 8)
	rel := series + "/" + series + " 001.cbz"
	colorComic(t, filepath.Join(root, rel), "", 2, red)
	mustScan(t, srv, root)
	h := srv.NewRouter()
	all, _ := srv.Store.ListSeries()
	if len(all) != 1 {
		t.Fatalf("%d series", len(all))
	}
	id := pathToID(rel)
	if len(id) < 255 {
		t.Fatal("not long")
	}
	wantCover(t, srv, "/comics/"+id+"/cover", "red 400x600")
	wantCover(t, srv, "/library/"+all[0].ID+"/cover", "red 400x600")
	saved := filepath.Join(srv.CoverDir, store.CoverFile("comic", id))
	if _, err := os.Stat(saved); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-48 * time.Hour)
	os.Chtimes(saved, past, past)
	if n, err := cleanCovers(srv.Store, srv.CoverDir); n != 0 || err != nil {
		t.Errorf("cleaned %d: %v", n, err)
	}
	// Renamed, it leaves no picture behind.
	req := httptest.NewRequest("PUT", "/comics/"+id+"/rename", strings.NewReader(`{"name":"`+series+` 002"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if _, err := os.Stat(saved); rec.Code != 200 || err == nil {
		t.Errorf("rename: %d %s, %v", rec.Code, rec.Body, err)
	}
}

// Task 123: the series' cover can be made after its first comic was renamed, in
// each way that can happen.
func TestSeriesCoverAfterRename(t *testing.T) {
	put := func(h http.Handler, method, url, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, url, strings.NewReader(body)))
		return rec
	}
	for name, rename := range map[string]func(srv *Server, h http.Handler, root string) *httptest.ResponseRecorder{
		"comic": func(_ *Server, h http.Handler, _ string) *httptest.ResponseRecorder {
			return put(h, "PUT", "/comics/"+pathToID("Saga/Saga 001.cbz")+"/rename", `{"name":"Zz 001"}`)
		},
		"folder": func(_ *Server, h http.Handler, _ string) *httptest.ResponseRecorder {
			return put(h, "PUT", "/series/saga/rename-folder", `{"name":"Saga (2012)"}`)
		},
		"moved by another app": func(_ *Server, h http.Handler, root string) *httptest.ResponseRecorder {
			from, to := filepath.Join(root, "Saga", "Saga 001.cbz"), filepath.Join(root, "Saga", "Zz 001.cbz")
			os.Rename(from, to)
			return put(h, "POST", "/integration/file-move", `{"old_path":"`+from+`","new_path":"`+to+`"}`)
		},
		"in Finder": func(srv *Server, _ http.Handler, root string) *httptest.ResponseRecorder {
			os.Rename(filepath.Join(root, "Saga", "Saga 001.cbz"), filepath.Join(root, "Saga", "Zz 001.cbz"))
			mustScan(t, srv, root)
			return httptest.NewRecorder()
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, root := coverServer(t)
			colorComic(t, filepath.Join(root, "Saga", "Saga 001.cbz"), "", 2, red)
			colorComic(t, filepath.Join(root, "Saga", "Saga 002.cbz"), "", 2, green)
			mustScan(t, srv, root)
			h := srv.NewRouter()
			if rec := rename(srv, h, root); rec.Code != 200 {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			os.RemoveAll(srv.CoverDir)
			os.Mkdir(srv.CoverDir, 0o755)
			all, _ := srv.Store.ListSeries()
			for _, s := range all {
				if rec := get(h, "/library/"+s.ID+"/cover"); rec.Code != 200 {
					t.Errorf("%s (cover %s): %d %s", s.ID, s.CoverPath, rec.Code, rec.Body)
				}
			}
		})
	}
}

// Task 825: a download takes longer than the server gives any answer.
func TestLongDownload(t *testing.T) {
	srv, root := coverServer(t)
	path := filepath.Join(root, "Saga", "Saga 001.cbz")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, make([]byte, 40<<20), 0o644)
	ts := httptest.NewUnstartedServer(srv.NewRouter())
	ts.Config.WriteTimeout = time.Second
	ts.Start()
	defer ts.Close()
	res, err := http.Get(ts.URL + "/comics/" + pathToID("Saga/Saga 001.cbz") + "/download")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	time.Sleep(1500 * time.Millisecond)
	if n, err := io.Copy(io.Discard, res.Body); n != 40<<20 || err != nil {
		t.Errorf("%d bytes: %v", n, err)
	}
}

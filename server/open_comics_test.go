package server

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func copyFixture(t *testing.T, name, to string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "archive", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(to), 0o755)
	if err := os.WriteFile(to, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// openAll scans the library and opens a comic as SpinRack does.
func openAll(t *testing.T, srv *Server, rel string, pages int) {
	t.Helper()
	srv.CoverDir = t.TempDir()
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
	id := pathToID(rel)
	if !srv.Store.ComicExists(id) {
		t.Fatalf("%s isn't listed", rel)
	}
	seriesID, err := srv.Store.SeriesIDForComic(id)
	if err != nil {
		t.Fatal(err)
	}
	h := srv.NewRouter()
	for _, path := range []string{"/pages/0", "/pages/0/thumbnail", "/cover", "/info", "/manifest", "/download"} {
		if w := get(h, "/comics/"+id+path); w.Code != 200 || w.Body.Len() == 0 {
			t.Errorf("%s%s: %d %s", rel, path, w.Code, w.Body)
		}
	}
	if w := get(h, "/library/"+seriesID+"/cover"); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("series cover: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get(h, "/comics/"+id+"/info"); !strings.Contains(w.Body.String(), `"page_count":`) {
		t.Errorf("info: %s", w.Body)
	}
	for n, want := range map[string]int{strconv.Itoa(pages - 1): 200, strconv.Itoa(pages): 404} {
		if w := get(h, "/comics/"+id+"/pages/"+n); w.Code != want {
			t.Errorf("page %s: %d, want %d", n, w.Code, want)
		}
	}
}

func TestTwoDotsInAName(t *testing.T) {
	for _, rel := range []string{
		"What If/What If... 001.cbz",
		"What If... (2021)/What If... 001.cbz",
		"Wait..what/a..b...cbz",
	} {
		srv := newTestServer(t)
		copyFixture(t, "test.cbz", filepath.Join(srv.ComicDirs[0], rel))
		openAll(t, srv, rel, 3)
		w := get(srv.NewRouter(), "/browse?path="+url.QueryEscape(filepath.Dir(rel)))
		if w.Code != 200 || !strings.Contains(w.Body.String(), filepath.Base(rel)) {
			t.Errorf("browse %s: %d %s", rel, w.Code, w.Body)
		}
	}
}

func TestClimbingOutIsRefused(t *testing.T) {
	base := t.TempDir()
	srv := newTestServer(t)
	root := filepath.Join(base, "comics")
	srv.ComicDirs = []string{root}
	copyFixture(t, "test.cbz", filepath.Join(root, "S", "in.cbz"))
	copyFixture(t, "test.cbz", filepath.Join(base, "secret.cbz"))
	copyFixture(t, "test.cbz", filepath.Join(base, "comics-private", "secret.cbz")) // shares the root's prefix
	h := srv.NewRouter()
	for _, rel := range []string{
		"../secret.cbz", "S/../../secret.cbz", "./../secret.cbz", "S/../../comics-private/secret.cbz",
		"../comics-private/secret.cbz", "/../secret.cbz", "..", filepath.Join(base, "secret.cbz"),
	} {
		for _, path := range []string{"/pages/0", "/cover", "/download", "/info"} {
			if w := get(h, "/comics/"+pathToID(rel)+path); w.Code != 404 {
				t.Errorf("%s%s: %d", rel, path, w.Code)
			}
		}
	}
	for _, dir := range []string{"..", "../comics-private", "S/../..", "/../comics-private"} {
		if w := get(h, "/browse?path="+url.QueryEscape(dir)); strings.Contains(w.Body.String(), "secret") {
			t.Errorf("browse %s: %d %s", dir, w.Code, w.Body)
		}
	}
	for _, dir := range []string{"", "/", ".", "S", "/S"} {
		if w := get(h, "/browse?path="+url.QueryEscape(dir)); w.Code != 200 || w.Body.String() == "null\n" {
			t.Errorf("browse %q: %d %s", dir, w.Code, w.Body)
		}
	}
}

func TestRAR5ComicOpens(t *testing.T) {
	for _, name := range []string{"rar5.cbr", "rar5-solid.cbr"} {
		srv := newTestServer(t)
		copyFixture(t, name, filepath.Join(srv.ComicDirs[0], "Made Up", "Made Up 001.cbr"))
		openAll(t, srv, "Made Up/Made Up 001.cbr", 4)
	}
}

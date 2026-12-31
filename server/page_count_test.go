package server

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func addPages(t *testing.T, path string, pages int, info string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for i := range pages {
		w, _ := zw.Create(fmt.Sprintf("%03d.jpg", i))
		w.Write([]byte("page"))
	}
	if info != "" {
		w, _ := zw.Create("ComicInfo.xml")
		w.Write([]byte(info))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// Whatever the details say, a reader is told how many pages there are.
func TestPageCountIsThePicturesInTheFile(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	want := map[string]int{}
	for i, tag := range []string{"", "<PageCount>1</PageCount>", "<PageCount>3</PageCount>", "<PageCount>40</PageCount>", "<PageCount>-1</PageCount>"} {
		rel := fmt.Sprintf("Saga/Saga %03d.cbz", i)
		addPages(t, filepath.Join(root, rel), 3, "<ComicInfo><Title>T</Title>"+tag+"</ComicInfo>")
		want[rel] = 3
	}
	addPages(t, filepath.Join(root, "Saga/none.cbz"), 0, "<ComicInfo><PageCount>22</PageCount></ComicInfo>")
	want["Saga/none.cbz"] = 0
	h := srv.NewRouter()
	check := func() {
		t.Helper()
		for rel, n := range want {
			var info struct {
				PageCount int `json:"page_count"`
			}
			if w := get(h, "/comics/"+pathToID(rel)+"/info"); json.Unmarshal(w.Body.Bytes(), &info) != nil || info.PageCount != n {
				t.Errorf("%s: %s, want %d pages", rel, w.Body, n)
			}
			if n > 0 {
				if w := get(h, fmt.Sprintf("/comics/%s/pages/%d", pathToID(rel), n-1)); w.Code != 200 {
					t.Errorf("%s: last page %d", rel, w.Code)
				}
			}
		}
	}
	check()

	// Another file takes the place of one that is open.
	rel := "Saga/Saga 001.cbz"
	addPages(t, filepath.Join(root, rel), 5, "")
	want[rel] = 5
	check()
}

// A reading place saved with a wrong count doesn't hide pages over OPDS.
func TestOPDSPageCountIsTheFiles(t *testing.T) {
	srv := newTestServer(t)
	rel := "Saga/Saga 001.cbz"
	addPages(t, filepath.Join(srv.ComicDirs[0], rel), 3, "")
	p := &store.Progress{TotalPages: 1}
	if n := srv.opdsPageCount(pathToID(rel), "Saga 001.cbz", p); n != 3 {
		t.Errorf("%d pages", n)
	}
	// Not opened for a CBR, and can't be for a file that is away.
	for _, name := range []string{"Saga 002.cbr", "Saga 003.cbz"} {
		if n := srv.opdsPageCount(pathToID("Saga/"+name), name, p); n != 1 {
			t.Errorf("%s: %d pages", name, n)
		}
	}
}

// Files that trade names: each shows its own pages at once.
func TestOpenComicsThatTradeNames(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	a, b := filepath.Join(root, "Saga/1.cbz"), filepath.Join(root, "Saga/2.cbz")
	addPages(t, a, 2, "")
	addPages(t, b, 4, "")
	os.Chtimes(b, time.Time{}, time.Unix(1000, 0))
	h := srv.NewRouter()
	count := func(rel string) string { return get(h, "/comics/"+pathToID(rel)+"/info").Body.String() }
	count("Saga/1.cbz")
	count("Saga/2.cbz")
	os.Rename(a, a+"x")
	os.Rename(b, a)
	os.Rename(a+"x", b)
	if one, two := count("Saga/1.cbz"), count("Saga/2.cbz"); !strings.Contains(one, `"page_count":4`) || !strings.Contains(two, `"page_count":2`) {
		t.Errorf("1: %s 2: %s", one, two)
	}
}

// Opening a long series in another reader app reads none of its comics: the scan
// counted their pages. One that changed since is counted again.
func TestOPDSSeriesOpensNoComics(t *testing.T) {
	const comics = 600 // more than the cache holds
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	file := func(i int) string { return filepath.Join(root, "Saga", fmt.Sprintf("Saga %03d.cbz", i)) }
	for i := range comics {
		addPages(t, file(i), 3, "")
	}
	mustScan(t, srv, root)
	for i := range comics {
		if err := os.WriteFile(file(i), []byte("no comic"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := srv.NewRouter()
	n := 0
	for page := 1; page <= comics/opdsPageSize; page++ {
		n += strings.Count(get(h, fmt.Sprintf("/opds/series/saga?page=%d", page)).Body.String(), `count="3"`)
	}
	if n != comics {
		t.Errorf("%d comics have their pages, want %d", n, comics)
	}
	id := pathToID("Saga/Saga 001.cbz")
	if n := srv.kosyncPageCount(id); n != 3 {
		t.Errorf("KOReader is told %d pages", n)
	}
	addPages(t, file(1), 8, "")
	mustScan(t, srv, root)
	if n := srv.opdsPageCount(id, "Saga 001.cbz", nil); n != 8 {
		t.Errorf("%d pages after the comic changed", n)
	}
	if n := srv.opdsPageCount(pathToID("Saga/Saga 002.cbz"), "Saga 002.cbz", nil); n != 0 {
		t.Errorf("%d pages in a damaged comic", n)
	}
}

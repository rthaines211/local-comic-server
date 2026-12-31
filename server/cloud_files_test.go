package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/incloud"
)

// cloud pretends that files are only in iCloud: it takes them off the disk's
// hands, so that a test fails when something reads them anyway.
type cloud struct {
	only    map[string]bool
	fetched atomic.Int32
}

func pretendCloud(t *testing.T) *cloud {
	t.Helper()
	c := &cloud{only: map[string]bool{}}
	read := incloud.Read
	incloud.Pretend = func(path string) bool { return c.only[path] }
	incloud.Read = func(path string) error {
		c.fetched.Add(1)
		c.back(t, path)
		return nil
	}
	t.Cleanup(func() { incloud.Pretend, incloud.Read = nil, read })
	return c
}

// out takes the comics' contents away and keeps their size and date.
func (c *cloud) out(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".away"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, fi.Size()), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, fi.ModTime(), fi.ModTime())
		c.only[path] = true
	}
}

func (c *cloud) back(t *testing.T, path string) {
	if err := os.Rename(path+".away", path); err != nil {
		t.Error(err)
	}
	delete(c.only, path)
}

func TestComicsOnlyInCloud(t *testing.T) {
	srv, c := newTestServer(t), pretendCloud(t)
	srv.CoverDir = t.TempDir()
	root := srv.ComicDirs[0]
	at := func(rel string) string { return filepath.Join(root, rel) }
	addComics(t, root, "Batman/Batman 001.cbz")
	os.MkdirAll(at("Saga"), 0o755)
	createTestCBZ(t, at("Saga/Saga 001.cbz"), "Brian K. Vaughan", "Fiona Staples", "Image")
	mustScan(t, srv, root)
	addComic(t, root, "Saga/Saga 002.cbz", "b")
	addComic(t, root, "New/New 001.cbz", "n")
	addComic(t, root, "New/Papers.pdf", "p")
	old := time.Now().Add(-time.Hour)
	for _, rel := range []string{"Saga/Saga 002.cbz", "New/New 001.cbz", "New/Papers.pdf"} {
		os.Chtimes(at(rel), old, old)
	}
	c.out(t, at("Saga/Saga 001.cbz"), at("Saga/Saga 002.cbz"), at("New/New 001.cbz"), at("New/Papers.pdf"))
	if err := os.WriteFile(at("New/.New 002.cbz.icloud"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	snap := mustScan(t, srv, root)
	want := []string{"batman: Batman 001.cbz", "new: New 001.cbz", "saga: Saga 001.cbz, Saga 002.cbz"}
	if got := library(t, srv.Store); !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	if len(snap.CloudFolders) != 1 || snap.CloudFolders[0].Path != root || snap.CloudFolders[0].Comics != 5 ||
		!strings.Contains(snap.CloudFolders[0].Text, "Download Now") {
		t.Errorf("told %+v", snap.CloudFolders)
	}
	if n := c.fetched.Load(); n != 0 {
		t.Errorf("a scan downloaded %d", n)
	}
	if list, n := srv.unreadableComics(nil); n != 0 {
		t.Errorf("called damaged: %+v", list)
	}
	if snap.WarningCount != 0 || len(snap.SkippedFolders) != 0 {
		t.Errorf("warned: %+v", snap)
	}
	saga, err := srv.Store.GetSeries("saga")
	if err != nil || saga.Writer != "Brian K. Vaughan" {
		t.Errorf("Saga lost its writer: %+v, %v", saga, err)
	}

	// Someone opens one: it comes, and only that one.
	id := pathToID("Saga/Saga 002.cbz")
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/comics/"+id+"/pages/0", nil)
	r.SetPathValue("id", id)
	r.SetPathValue("num", "0")
	srv.HandleComicPage(w, r)
	if w.Code != 200 || c.fetched.Load() != 1 {
		t.Errorf("opening: %d %s, %d downloads", w.Code, w.Body, c.fetched.Load())
	}

	// And after a download of the rest a scan reads them, though neither the
	// size nor the date says that anything changed.
	for _, rel := range []string{"Saga/Saga 001.cbz", "New/New 001.cbz", "New/Papers.pdf"} {
		c.back(t, at(rel))
	}
	os.Remove(at("New/.New 002.cbz.icloud"))
	if snap = mustScan(t, srv, root); len(snap.CloudFolders) != 0 {
		t.Errorf("still told %+v", snap.CloudFolders)
	}
	for _, rel := range []string{"New/New 001.cbz", "Saga/Saga 002.cbz"} {
		if _, problem, err := srv.Store.FileRead(pathToID(rel)); err != nil || problem != "" {
			t.Errorf("%s: %q, %v", rel, problem, err)
		}
	}
}

// A download that takes long is said, and goes on.
func TestSlowCloud(t *testing.T) {
	srv, c := newTestServer(t), pretendCloud(t)
	path := filepath.Join(srv.ComicDirs[0], "Saga/Saga 001.cbz")
	addComics(t, srv.ComicDirs[0], "Saga/Saga 001.cbz")
	mustScan(t, srv, srv.ComicDirs[0])
	c.out(t, path)
	wait, release := cloudWait, make(chan struct{})
	cloudWait = 10 * time.Millisecond
	t.Cleanup(func() { cloudWait = wait })
	done := make(chan struct{})
	incloud.Read = func(string) error { <-release; defer close(done); return nil }

	id := pathToID("Saga/Saga 001.cbz")
	ask := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/comics/"+id+"/download", nil)
		r.SetPathValue("id", id)
		srv.HandleDownloadComic(w, r)
		return w
	}
	if w := ask(); w.Code != 500 || !strings.Contains(w.Body.String(), `"in_cloud"`) || !strings.Contains(w.Body.String(), "iCloud") {
		t.Errorf("answered %d %s", w.Code, w.Body)
	}
	// Its cover isn't worth a download.
	if _, err := comicCover(path); err == nil {
		t.Error("made a cover")
	}
	close(release)
	<-done
}

func TestArrived(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	addComics(t, root, "Saga/Saga 001.cbz", "Batman/Batman 001.cbz")
	mustScan(t, srv, root)
	ask := func(query string) (out arrivedAnswer) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.HandleArrived(w, httptest.NewRequest("GET", "/library/arrived"+query, nil))
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if a := ask("?since=0"); a.Comics != 0 || a.Latest != 0 {
		t.Errorf("the first scan is news: %+v", a)
	}
	addComic(t, root, "Saga/Saga 002.cbz", "2")
	addComic(t, root, "Saga/Saga 003.cbz", "3")
	addComic(t, root, "Batman/Batman 002.cbz", "4")
	addComic(t, root, "Hidden/Hidden 001.cbz", "5")
	mustScan(t, srv, root)
	if err := srv.Store.SetSeriesHidden([]string{"hidden"}, true); err != nil {
		t.Fatal(err)
	}
	a := ask("?since=0")
	if a.Comics != 3 || a.SeriesCount != 2 || a.Series[0].Name != "Saga" || a.Series[0].Comics != 2 || a.Series[1].Title != "Batman #2" || a.Latest == 0 {
		t.Errorf("got %+v", a)
	}
	if b := ask("?since=" + strconv.FormatInt(a.Latest, 10)); b.Comics != 0 || b.Latest != a.Latest {
		t.Errorf("told twice: %+v", b)
	}
	if b := ask(""); b.Comics != 0 || b.Latest != a.Latest {
		t.Errorf("without since: %+v", b)
	}
}

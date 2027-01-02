package server

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/cache"
)

// visit opens a series of 600 comics in the catalog, every page of it, as the
// first visit after LCS started, and returns how many can be read page by page.
func visit(t *testing.T, srv *Server, id string) (streams int) {
	t.Helper()
	srv.Cache = cache.NewLRU(500)
	h := srv.NewRouter()
	for page := 1; ; page++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/opds/series/%s?page=%d", id, page), nil))
		if w.Code != 200 {
			t.Fatalf("page %d: %d %s", page, w.Code, w.Body)
		}
		streams += strings.Count(w.Body.String(), "pse:count=")
		if !strings.Contains(w.Body.String(), `rel="next"`) {
			return streams
		}
	}
}

func TestSecondVisitToALongSeriesOpensNothing(t *testing.T) {
	const comics = 600
	root := t.TempDir()
	for n := 1; n <= comics; n++ {
		addComics(t, root, fmt.Sprintf("Long/Long %03d.cbz", n))
	}
	// Some don't open, and that isn't tried again at every visit either.
	dir := filepath.Join(root, "Long")
	whole, err := os.ReadFile(filepath.Join(dir, "Long 001.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"Long 002.cbz": []byte("not a zip"), "Long 003.cbz": []byte("PK not one"), "Long 004.cbz": whole[:len(whole)-30]} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copyFixture(t, "rar5.cbr", filepath.Join(dir, "Long 601.cbr"))
	srv := newTestServer(t)
	mustScan(t, srv, root)
	srv.ComicDirs = []string{root}

	check := func(when string, atFirst bool) (streams int) {
		t.Helper()
		first := openedIn(t, root, func() { streams = visit(t, srv, "long") })
		if atFirst != (len(first) > 0) {
			t.Errorf("%s: the first visit opened %d comics", when, len(first))
		}
		if streams < comics-3 {
			t.Errorf("%s: %d comics can be read page by page", when, streams)
		}
		again := 0
		if opened := openedIn(t, root, func() { again = visit(t, srv, "long") }); len(opened) > 0 {
			t.Errorf("%s: the second visit opened %d comics, %s first", when, len(opened), opened[0])
		}
		if again != streams {
			t.Errorf("%s: %d comics can be read page by page, then %d", when, streams, again)
		}
		return streams
	}
	scanned := check("after a scan", false)

	// Before the details of the comics are read, which can take a night.
	if err := os.WriteFile(filepath.Join(dir, "Long 002.cbz"), whole, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Long 003.cbz"), whole, 0o644); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	if _, err := srv.Store.DB().Exec(`DELETE FROM issue_file_dates WHERE issue_id NOT IN (SELECT id FROM issues WHERE filename = 'Long 004.cbz')`); err != nil {
		t.Fatal(err)
	}
	if got := check("before the details", true); got < scanned {
		t.Errorf("%d comics can be read page by page, and %d after the scan", got, scanned)
	}
	unread, err := srv.Store.ListUnreadFiles()
	if err != nil || len(unread) != 1 || len(unread[0].Issues) != comics {
		t.Errorf("their details aren't read any more: %v, %v", len(unread), err)
	}

	// A device is told the number of pages once the details are read.
	before, _ := srv.Store.GetSeries("long")
	if _, err := srv.Store.DB().Exec(`UPDATE series SET updated_at = '2020-01-01 00:00:00'`); err != nil {
		t.Fatal(err)
	}
	if err := ReadFileDetails(srv.Store, func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	if now, _ := srv.Store.GetSeries("long"); now == nil || before == nil || now.UpdatedAt.Year() == 2020 {
		t.Error("no device hears of the page counts")
	}

	// A comic that was replaced is counted again.
	addPages(t, filepath.Join(dir, "Long 001.cbz"), 9, "")
	mustScan(t, srv, root)
	id := pathToID("Long/Long 001.cbz")
	if n := srv.opdsPageCount(id, "Long 001.cbz", nil); n != 9 {
		t.Errorf("the new copy has %d pages, want 9", n)
	}
}

package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

func idOf(t *testing.T, srv *Server, series, file string) string {
	t.Helper()
	issues, err := srv.Store.ListIssues(series)
	if err != nil {
		t.Fatal(err)
	}
	for _, iss := range issues {
		if iss.Filename == file {
			return iss.ID
		}
	}
	t.Fatalf("%s isn't in %s", file, series)
	return ""
}

func howMany(t *testing.T, srv *Server, series string) int {
	t.Helper()
	issues, err := srv.Store.ListIssues(series)
	if err != nil {
		t.Fatal(err)
	}
	return len(issues)
}

func TestRescanOneSeries(t *testing.T) {
	srv, root, second := newTestServer(t), t.TempDir(), t.TempDir()
	ss := admin.NewScanState()
	at := func(rel string) string { return filepath.Join(root, rel) }
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Volume 2/Saga 007.cbz", "a2")
	addComic(t, second, "Saga/Saga 009.cbz", "a9")
	addComic(t, root, "Saga/Lying Cat/Lying Cat 001.cbz", "cat") // a series of its own
	addComic(t, root, "Monstress/Monstress 001.cbz", "b")
	addComic(t, root, "Hellboy 001.cbz", "h")
	dirs := []string{root, second}
	if err := ScanLibrary(dirs, srv.Store, srv.CoverDir, ss); err != nil {
		t.Fatal(err)
	}
	cat := one(t, srv.Store, `SELECT id FROM series WHERE folder_path LIKE '%Lying Cat'`)
	found := *ss.Snapshot().Found
	scannedAt := ss.Snapshot().LastScanAt
	srv.Store.UpsertProgress(store.Progress{ComicID: idOf(t, srv, "saga", "Saga 001.cbz"), CurrentPage: 3, TotalPages: 9})

	rescan := func(id string, want admin.SeriesScan) {
		t.Helper()
		if err := RescanSeries(dirs, srv.Store, srv.CoverDir, ss, id); err != nil && !want.Failed {
			t.Fatal(err)
		}
		want.SeriesID = id
		if got := *ss.Snapshot().SeriesScan; got != want || ss.IsScanning() {
			t.Errorf("%s: %+v, want %+v", id, got, want)
		}
	}
	rescan("saga", admin.SeriesScan{})
	addComic(t, root, "Saga/Saga 002.cbz", "c")
	addComic(t, root, "Saga/Volume 2/Saga 008.cbz", "c2")
	addComic(t, root, "Monstress/Monstress 002.cbz", "d")
	addComic(t, root, "Descender/Descender 001.cbz", "e")
	rescan("saga", admin.SeriesScan{NewIssues: 2})
	if n := howMany(t, srv, "saga"); n != 5 {
		t.Errorf("Saga has %d", n)
	}
	if n := howMany(t, srv, "monstress"); n != 1 {
		t.Errorf("Monstress was scanned too: %d", n)
	}
	if ok, _ := srv.Store.SeriesExists("descender"); ok {
		t.Error("the whole library was scanned")
	}
	if got := ss.Snapshot(); *got.Found != found || !got.LastScanAt.Equal(scannedAt) {
		t.Errorf("what the last whole scan found is gone: %+v", got)
	}

	// Something gone, moved or in a new folder: the whole library, and nothing lost.
	os.Rename(at("Saga/Saga 001.cbz"), at("Saga/Saga #001.cbz"))
	rescan("saga", admin.SeriesScan{WholeLibrary: true})
	if p := placeOf(t, srv.Store, idOf(t, srv, "saga", "Saga #001.cbz")); p != "3/9" {
		t.Errorf("the reading place is %s", p)
	}
	if ok, _ := srv.Store.SeriesExists("descender"); !ok {
		t.Error("the whole library wasn't scanned")
	}
	srv.Store.UpsertProgress(store.Progress{ComicID: idOf(t, srv, "monstress", "Monstress 002.cbz"), CurrentPage: 4, TotalPages: 9})
	os.Rename(at("Monstress/Monstress 002.cbz"), at("Saga/Monstress 002.cbz"))
	rescan("saga", admin.SeriesScan{WholeLibrary: true, NewIssues: 1})
	if p := placeOf(t, srv.Store, idOf(t, srv, "saga", "Monstress 002.cbz")); p != "4/9" {
		t.Errorf("the moved comic's reading place is %s", p)
	}
	addComic(t, root, "Saga/Volume 3/Saga 013.cbz", "f")
	rescan("saga", admin.SeriesScan{WholeLibrary: true, NewIssues: 1})
	rescan("hellboy", admin.SeriesScan{WholeLibrary: true})
	os.RemoveAll(at("Descender"))
	rescan("descender", admin.SeriesScan{WholeLibrary: true, Gone: true, RemovedIssues: 1})
	rescan("saga", admin.SeriesScan{})
	rescan(cat, admin.SeriesScan{})

	// A folder of it is on a drive that is away.
	store.SetOfflineRoots([]string{second})
	t.Cleanup(func() { store.SetOfflineRoots(nil) })
	n := howMany(t, srv, "saga")
	rescan("saga", admin.SeriesScan{WholeLibrary: true})
	if howMany(t, srv, "saga") != n {
		t.Error("comics on the drive that is away are gone")
	}
}

func TestRescanSeriesRequest(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	addComics(t, root, "Saga/Saga 001.cbz")
	mustScan(t, srv, root)
	asked, free := "", true
	srv.RescanSeries = func(id string) bool { asked = id; return free }
	post := func(id string) int { return call(t, srv, http.MethodPost, "/library/"+id+"/refresh", "", nil) }
	if c := post("saga"); c != 202 || asked != "saga" {
		t.Errorf("%d %q", c, asked)
	}
	free = false
	if c := post("saga"); c != 409 {
		t.Errorf("while scanning: %d", c)
	}
	if c := post("never"); c != 404 {
		t.Errorf("no such series: %d", c)
	}
	store.SetOfflineRoots([]string{root})
	t.Cleanup(func() { store.SetOfflineRoots(nil) })
	if c := post("saga"); c != 503 {
		t.Errorf("away: %d", c)
	}
}

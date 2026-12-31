package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// scanWith scans roots, with the server serving them, and returns the status.
func scanWith(t *testing.T, srv *Server, roots ...string) (admin.ScanSnapshot, error) {
	t.Helper()
	t.Cleanup(func() { store.SetLibraryRoots(nil) })
	srv.ComicDirs = roots
	if srv.CoverDir == "" {
		srv.CoverDir = t.TempDir()
	}
	ss := admin.NewScanState()
	err := ScanLibrary(roots, srv.Store, srv.CoverDir, ss)
	return ss.Snapshot(), err
}

func mustScan(t *testing.T, srv *Server, roots ...string) admin.ScanSnapshot {
	t.Helper()
	snap, err := scanWith(t, srv, roots...)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// library is every series with its files, as "id: a.cbz, b.cbz".
func library(t *testing.T, st *store.Store) []string {
	t.Helper()
	all, err := st.ListSeries()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range all {
		issues, err := st.ListIssues(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, i := range issues {
			names = append(names, i.Filename)
		}
		out = append(out, s.ID+": "+strings.Join(names, ", "))
	}
	slices.Sort(out)
	return out
}

func wantLibrary(t *testing.T, st *store.Store, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := library(t, st); !slices.Equal(got, want) {
		t.Errorf("library:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// wantReadable checks that every issue in the library opens under its id.
func wantReadable(t *testing.T, srv *Server) {
	t.Helper()
	h := srv.NewRouter()
	all, _ := srv.Store.ListSeries()
	for _, s := range all {
		issues, _ := srv.Store.ListIssues(s.ID)
		for _, i := range issues {
			for _, path := range []string{"/pages/0", "/cover"} {
				if rec := get(h, "/comics/"+i.ID+path); rec.Code != http.StatusOK {
					t.Errorf("%s %s%s: %d %s", s.ID, i.Filename, path, rec.Code, rec.Body)
				}
			}
		}
		if rec := get(h, "/series/"+s.ID+"/cover"); rec.Code != http.StatusOK && rec.Code != http.StatusNotFound {
			t.Errorf("%s cover: %d", s.ID, rec.Code)
		}
	}
}

// Task 1: loose comics.

func TestScanLooseComics(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Batman 001 (2016).cbz", "Batman 002 (2017).cbz", "Batman 010.cbz",
		"Saga #1.cbz", "Watchmen.cbz", "Hellboy/Hellboy 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	want := []string{
		"batman: Batman 001 (2016).cbz, Batman 002 (2017).cbz, Batman 010.cbz",
		"saga: Saga #1.cbz", "watchmen: Watchmen.cbz", "hellboy: Hellboy 001.cbz"}
	wantLibrary(t, srv.Store, want...)
	wantReadable(t, srv)

	addUserRows(t, srv.Store)
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, want...)
	wantRows(t, srv.Store, "batman", 3)

	// A client is told the folder the files are really in.
	if body := get(srv.NewRouter(), "/library").Body.String(); strings.Contains(body, ".loose") || !strings.Contains(body, `"folder_path":"`+root+`"`) {
		t.Errorf("/library: %s", body)
	}

	// One more, one gone, and the last of a series gone.
	os.Remove(filepath.Join(root, "Batman 002 (2017).cbz"))
	os.Remove(filepath.Join(root, "Watchmen.cbz"))
	addComics(t, root, "Batman 011.cbz")
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "batman: Batman 001 (2016).cbz, Batman 010.cbz, Batman 011.cbz",
		"saga: Saga #1.cbz", "hellboy: Hellboy 001.cbz")
}

func TestScanLooseComicsJoinTheirFolder(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Saga 001.cbz", "Saga 003.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	addUserRows(t, srv.Store)

	addComics(t, root, "Saga/Saga 002.cbz") // the folder comes later
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz, Saga 002.cbz, Saga 003.cbz")
	addUserRows(t, srv.Store)
	wantRows(t, srv.Store, "saga", 3)
	s, _ := srv.Store.GetSeries("saga")
	if s.FolderPath != filepath.Join(root, "Saga") {
		t.Errorf("folder %s", s.FolderPath)
	}
	wantReadable(t, srv)

	// Also when the series is spread over volume folders.
	addComics(t, root, "Naruto/Volume 1/Naruto 001.cbz", "Naruto 099.cbz")
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz, Saga 002.cbz, Saga 003.cbz",
		"naruto: Naruto 001.cbz, Naruto 099.cbz")
	wantReadable(t, srv)
}

// The name a loose series goes by must not follow its first file, or its
// folder path would change with it.
func TestScanLooseSeriesKeepsItsName(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Batman 002.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	addUserRows(t, srv.Store)
	addComics(t, root, "BATMAN 001.cbz")
	mustScan(t, srv, root)
	addUserRows(t, srv.Store)
	wantRows(t, srv.Store, "batman", 2)
	if s, _ := srv.Store.GetSeries("batman"); s.Name != "Batman" || s.FolderPath != store.LooseFolder(root, "Batman") {
		t.Errorf("%+v", s)
	}
}

func TestLooseSeriesRefusesFolderRename(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Saga 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodPut, "/series/saga/rename-folder", strings.NewReader(`{"name":"Saga (2012)"}`)),
		httptest.NewRequest(http.MethodPost, "/series/saga/apply-template", nil),
	} {
		req.SetPathValue("id", "saga")
		rec := httptest.NewRecorder()
		if strings.HasSuffix(req.URL.Path, "folder") {
			srv.HandleRenameFolder(rec, req)
		} else {
			srv.HandleApplyTemplate(rec, req)
		}
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no folder of its own") {
			t.Errorf("%s: %d %s", req.URL.Path, rec.Code, rec.Body)
		}
	}
	issues, _ := srv.Store.ListIssues("saga")
	if store.InTwinFolder(store.LooseFolder(root, "Saga"), issues[0].ID, issues[0].Filename, "") {
		t.Error("a loose comic is not in a twin folder; it can be renamed")
	}
}

// A share that comes back with a new device id must be known by its loose
// comics too, or it is never scanned again.
func TestHoldsLibraryLoose(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Saga 001.cbz", "Batman 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	if !holdsLibrary(srv.Store, root) {
		t.Error("the library is there")
	}
	os.Remove(filepath.Join(root, "Saga 001.cbz"))
	os.Remove(filepath.Join(root, "Batman 001.cbz"))
	if holdsLibrary(srv.Store, root) {
		t.Error("an empty folder isn't the library")
	}
}

// Task 3: damaged comics.

func addDamaged(t *testing.T, root string, n int) {
	t.Helper()
	for i := range n {
		p := filepath.Join(root, fmt.Sprintf("Bad %02d", i), "x 001.cbz")
		os.MkdirAll(filepath.Dir(p), 0755)
		if err := os.WriteFile(p, []byte("not a zip"), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScanGoesOnPastDamagedComics(t *testing.T) {
	root := t.TempDir()
	addDamaged(t, root, maxConsecutiveScanFailures+3)
	os.WriteFile(filepath.Join(root, "Bad 00", "x 001.cbz"), nil, 0644) // empty: a download that never began
	addComics(t, root, "Zorro/Zorro 001.cbz")
	srv := newTestServer(t)
	snap := mustScan(t, srv, root)
	if _, err := srv.Store.GetSeries("zorro"); err != nil {
		t.Error("the series after the damaged ones is missing")
	}
	named := 0
	for _, e := range snap.LogEntries {
		if e.Level == "WARN" && strings.Contains(e.Message, "can't open ") {
			named++
		}
	}
	if named != maxConsecutiveScanFailures+3 {
		t.Errorf("%d damaged comics named", named)
	}
}

// breakDrive makes every comic under root impossible to read: each is a link
// to nothing, which lists like a file and fails to open, as on a share that
// went away but still answers from its cache.
func breakDrive(t *testing.T, root string) {
	t.Helper()
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			os.Remove(p)
			if err := os.Symlink("/nowhere/x.cbz", p); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
}

func TestScanLostDriveRemovesNothing(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for i := range 8 {
		addComics(t, a, fmt.Sprintf("Series %d/x 001.cbz", i))
	}
	addComics(t, a, "Gone/Gone 001.cbz")
	addComics(t, b, "Beta/Beta 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, a, b)
	addUserRows(t, srv.Store)

	// The drive of a goes away in the middle of the next scan. (No comic here
	// has details, so each scan opens them all again.)
	os.RemoveAll(filepath.Join(a, "Gone"))
	breakDrive(t, a)
	addComics(t, b, "New/New 001.cbz")
	snap := mustScan(t, srv, a, b)
	for i := range 8 {
		wantRows(t, srv.Store, fmt.Sprintf("series-%d", i), 1)
	}
	wantRows(t, srv.Store, "gone", 1)
	if _, err := srv.Store.GetSeries("new"); err != nil {
		t.Error("the other folder wasn't scanned")
	}
	if !slices.Equal(snap.UnreadableFolders, []string{a}) {
		t.Errorf("unreadable folders %v", snap.UnreadableFolders)
	}

	// With nothing else to scan it is an error, and still removes nothing.
	if _, err := scanWith(t, srv, a); err == nil {
		t.Error("want an error when the only drive is lost")
	}
	wantRows(t, srv.Store, "gone", 1)
	wantRows(t, srv.Store, "beta", 1)
}

func TestFileReads(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.cbz")
	if fileReads(p) {
		t.Error("a missing file doesn't read")
	}
	for _, size := range []int{0, 9, 300 << 10} {
		os.WriteFile(p, make([]byte, size), 0644)
		if !fileReads(p) {
			t.Errorf("a file of %d bytes reads", size)
		}
	}
	if fileReads(dir) {
		t.Error("a read error must not count as a damaged file")
	}
}

// Task 12: one unreadable folder.

func TestScanGoesOnPastUnreadableFolder(t *testing.T) {
	for _, badFirst := range []bool{true, false} {
		good, bad := t.TempDir(), t.TempDir()
		addComics(t, good, "Alpha/Alpha 001.cbz")
		addComics(t, bad, "Beta/Beta 001.cbz")
		roots := []string{good, bad}
		if badFirst {
			roots = []string{bad, good}
		}
		srv := newTestServer(t)
		mustScan(t, srv, roots...)
		addUserRows(t, srv.Store)
		addComics(t, good, "New/New 001.cbz")
		os.RemoveAll(bad)
		snap := mustScan(t, srv, roots...)
		wantRows(t, srv.Store, "beta", 1)
		wantRows(t, srv.Store, "alpha", 1)
		if _, err := srv.Store.GetSeries("new"); err != nil {
			t.Error("the readable folder wasn't scanned")
		}
		if !slices.Equal(snap.UnreadableFolders, []string{bad}) || snap.WarningCount == 0 {
			t.Errorf("unreadable folders %v, warnings %d", snap.UnreadableFolders, snap.WarningCount)
		}
	}
}

// Task 6: a folder inside another.

func nestedLibrary(t *testing.T) (srv *Server, outer, inner string) {
	t.Helper()
	outer = t.TempDir()
	inner = filepath.Join(outer, "DC")
	// Batman is in both: with ids from two library folders they would clash.
	addComics(t, outer, "Saga/Saga 001.cbz", "Batman/Batman 001.cbz",
		"DC/Batman/Batman 001.cbz", "DC/Batman/Batman 002.cbz",
		"DC/Sandman/Volume 1/Sandman 001.cbz", "DC/Sandman/Volume 2/Sandman 009.cbz")
	return newTestServer(t), outer, inner
}

func nestedWant(t *testing.T, srv *Server) {
	t.Helper()
	wantRows(t, srv.Store, "saga", 1)
	wantRows(t, srv.Store, "batman", 1)
	wantRows(t, srv.Store, "dc--batman", 2)
	wantRows(t, srv.Store, "dc--sandman", 2)
	if n, _ := srv.Store.SeriesCount(); n != 4 {
		t.Errorf("%d series, want 4: %v", n, library(t, srv.Store))
	}
	wantReadable(t, srv)
}

func TestAddFolderInsideAnother(t *testing.T) {
	srv, outer, inner := nestedLibrary(t)
	mustScan(t, srv, outer)
	addUserRows(t, srv.Store)
	nestedWant(t, srv)
	for range 2 {
		mustScan(t, srv, outer, inner)
		nestedWant(t, srv)
	}
	// Both are still listed as comics folders, each with its own series.
	body := get(srv.NewRouter(), "/sources").Body.String()
	for _, want := range []string{
		`"path":"` + outer + `","online":true,"writable":true,"series_count":2`,
		`"path":"` + inner + `","online":true,"writable":true,"series_count":2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/sources lacks %s: %s", want, body)
		}
	}
	mustScan(t, srv, outer) // and taken out again
	nestedWant(t, srv)
}

func TestBothFoldersFromTheStart(t *testing.T) {
	srv, outer, inner := nestedLibrary(t)
	mustScan(t, srv, inner, outer)
	addUserRows(t, srv.Store)
	nestedWant(t, srv)
}

func TestRemoveOuterFolderKeepsInner(t *testing.T) {
	srv, outer, inner := nestedLibrary(t)
	mustScan(t, srv, outer, inner)
	addUserRows(t, srv.Store)
	mustScan(t, srv, inner)
	wantLibrary(t, srv.Store, "batman: Batman 001.cbz, Batman 002.cbz", "sandman: Sandman 001.cbz, Sandman 009.cbz")
	wantRows(t, srv.Store, "batman", 2)
	wantRows(t, srv.Store, "sandman", 2)
	wantReadable(t, srv)
}

// The folder above comes second: the ids, and so a device's downloads, stay.
func TestAddFolderAroundAnother(t *testing.T) {
	outer := t.TempDir()
	inner := filepath.Join(outer, "DC")
	addComics(t, outer, "Saga/Saga 001.cbz", "DC/Batman/Batman 001.cbz", "DC/Flash 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, inner)
	addUserRows(t, srv.Store)
	mustScan(t, srv, inner, outer)
	wantRows(t, srv.Store, "batman", 1)
	wantRows(t, srv.Store, "flash", 1)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz", "batman: Batman 001.cbz", "flash: Flash 001.cbz")
	wantReadable(t, srv)

	// Only the outer one is left. "DC" is a series folder now.
	mustScan(t, srv, outer)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz", "dc--batman: Batman 001.cbz", "dc: Flash 001.cbz")
	wantRows(t, srv.Store, "dc--batman", 1)
	wantRows(t, srv.Store, "dc", 1)
	wantReadable(t, srv)
}

// A series folder picked by itself, after the library around it was removed.
func TestSeriesFolderBecomesLibraryFolder(t *testing.T) {
	outer := t.TempDir()
	addComics(t, outer, "Mixed/Batman 001.cbz", "Mixed/Saga 001.cbz", "Saga/Saga 001.cbz", "Hellboy/Hellboy 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, outer)
	addUserRows(t, srv.Store)
	mustScan(t, srv, filepath.Join(outer, "Mixed"), filepath.Join(outer, "Hellboy"))
	wantLibrary(t, srv.Store, "batman: Batman 001.cbz", "saga: Saga 001.cbz", "hellboy: Hellboy 001.cbz")
	wantRows(t, srv.Store, "batman", 1)
	wantRows(t, srv.Store, "saga", 1)
	wantRows(t, srv.Store, "hellboy", 1)
	wantReadable(t, srv)

	mustScan(t, srv, outer)
	wantLibrary(t, srv.Store, "mixed--batman: Batman 001.cbz", "mixed--saga: Saga 001.cbz", "saga: Saga 001.cbz", "hellboy: Hellboy 001.cbz")
	wantRows(t, srv.Store, "mixed--batman", 1)
	wantRows(t, srv.Store, "mixed--saga", 1)
	wantRows(t, srv.Store, "hellboy", 1)
}

func TestOfflineFolderInsideAnotherIsNotOpened(t *testing.T) {
	srv, outer, inner := nestedLibrary(t)
	mustScan(t, srv, outer, inner)
	addUserRows(t, srv.Store)
	declareOffline(t, inner)
	os.RemoveAll(filepath.Join(inner, "Batman")) // its mount point, left behind
	for range 2 {
		mustScan(t, srv, outer, inner)
		wantRows(t, srv.Store, "dc--batman", 2)
		wantRows(t, srv.Store, "dc--sandman", 2)
		wantRows(t, srv.Store, "batman", 1)
	}
	if !store.FolderOffline(filepath.Join(inner, "Batman")) {
		t.Error("its series must count as offline")
	}
}

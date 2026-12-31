package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/rename"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// askRename sends a rename through the handler and returns the answer.
func askRename(t *testing.T, h http.HandlerFunc, target, id, name string) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name})
	req := httptest.NewRequest(http.MethodPut, target, strings.NewReader(string(body)))
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	h(w, req)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return w.Code, out
}

func namesIn(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return strings.Join(out, ", ")
}

func TestNameThatStartsWithADotIsRefused(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	srv := scanned(t, root)
	srv.ComicDirs = []string{root}
	for _, name := range []string{".Saga", " .hidden", "..", ".", "...and more"} {
		if code, out := askRename(t, srv.HandleRenameComic, "/", store.PathToID("Saga/Saga 001.cbz"), name); code != 400 || out["error"] != rename.DotRefusal {
			t.Errorf("comic to %q: %d %v", name, code, out)
		}
		if code, out := askRename(t, srv.HandleRenameFolder, "/", "saga", name); code != 400 || out["error"] != rename.DotRefusal {
			t.Errorf("folder to %q: %d %v", name, code, out)
		}
	}
	// Dots elsewhere are fine.
	if code, out := askRename(t, srv.HandleRenameComic, "/", store.PathToID("Saga/Saga 001.cbz"), "What If... 001"); code != 200 {
		t.Errorf("%d %v", code, out)
	}
	if got := namesIn(t, filepath.Join(root, "Saga")); got != "What If... 001.cbz" {
		t.Errorf("on disk: %s", got)
	}
}

func TestTypedSeriesNameStaysWhenItsFolderIsRenamed(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "batman (2016)/Batman 001.cbz", "a")
	addComic(t, root, "saga/Saga 001.cbz", "b")
	srv := scanned(t, root)
	srv.ComicDirs = []string{root}
	exec(t, srv, `UPDATE series SET name = 'The Dark Knight' WHERE id = 'batman-2016'`)
	name := func(id string) string {
		s, err := srv.Store.GetSeries(id)
		if err != nil {
			t.Fatal(err)
		}
		return s.Name
	}
	rename := func(id, to, want string) {
		t.Helper()
		if code, out := askRename(t, srv.HandleRenameFolder, "/", id, to); code != 200 || out["name"] != want {
			t.Fatalf("%s to %s: %d %v", id, to, code, out)
		}
	}
	// In LCS.
	rename("batman-2016", "Batman Rebirth", "The Dark Knight")
	rename("saga", "Saga (2012)", "Saga (2012)")
	scanAgain(t, srv, root)
	if name("batman-rebirth") != "The Dark Knight" || name("saga-2012") != "Saga (2012)" {
		t.Errorf("%q, %q", name("batman-rebirth"), name("saga-2012"))
	}
	// Only capitals, on disk.
	move(t, root, "Batman Rebirth", "batman REBIRTH")
	move(t, root, "Saga (2012)", "SAGA (2012)")
	scanAgain(t, srv, root)
	if name("batman-rebirth") != "The Dark Knight" || name("saga-2012") != "SAGA (2012)" {
		t.Errorf("%q, %q", name("batman-rebirth"), name("saga-2012"))
	}
	// And in LCS.
	rename("batman-rebirth", "Batman Rebirth", "The Dark Knight")
	rename("saga-2012", "Saga (2012)", "Saga (2012)")
	if got := namesIn(t, root); got != "Batman Rebirth, Saga (2012)" {
		t.Errorf("on disk: %s", got)
	}
}

// Runs in full only on a disk like a Mac's; elsewhere the new name is free, and
// what is tested is that nothing is lost.
func TestOnlyCapitalsOfANameCanBeChanged(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"batman 001.cbz", "batman 002.cbz", "batman 003.cbz"} {
		addComic(t, root, "batman (2016)/"+n, n)
	}
	srv := scanned(t, root)
	srv.ComicDirs = []string{root}
	fillRows(t, srv.Store)
	exec(t, srv, `UPDATE issues SET writer = 'x' || rowid`)
	exec(t, srv, `UPDATE issue_match SET upstream_id = 'x' || rowid`)
	exec(t, srv, `UPDATE issue_enrichment SET title = 'x' || rowid`)
	exec(t, srv, `UPDATE issue_file_dates SET title = 'x' || rowid`)
	exec(t, srv, `UPDATE issues SET number = position + 1, format = 'single'`)
	was := dumpRows(t, srv.Store)
	dir := func(name string) string { return filepath.Join(root, name) }

	if code, out := askRename(t, srv.HandleRenameComic, "/", store.PathToID("batman (2016)/batman 001.cbz"), "Batman 001"); code != 200 {
		t.Fatalf("comic: %d %v", code, out)
	}
	if got := namesIn(t, dir("batman (2016)")); got != "Batman 001.cbz, batman 002.cbz, batman 003.cbz" {
		t.Errorf("on disk: %s", got)
	}
	if code, out := askRename(t, srv.HandleRenameFolder, "/", "batman-2016", "Batman (2016)"); code != 200 || out["id"] != "batman-2016" {
		t.Fatalf("folder: %d %v", code, out)
	}
	if got := namesIn(t, root); got != "Batman (2016)" {
		t.Errorf("on disk: %s", got)
	}
	if err := srv.Store.SaveRenameTemplates(map[string]string{"default": "BATMAN {number:03}", "single": "BATMAN {number:03}"}); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []string{"1", "0"} {
		_, out := askRename(t, srv.HandleApplyTemplate, "/?dry_run="+dry, "batman-2016", "")
		for _, r := range out["results"].([]any) {
			if r := r.(map[string]any); r["conflict"] != false || r["applied"] != (dry == "0") {
				t.Errorf("dry_run=%s: %v", dry, r)
			}
		}
	}
	if got := namesIn(t, dir("Batman (2016)")); got != "BATMAN 001.cbz, BATMAN 002.cbz, BATMAN 003.cbz" {
		t.Errorf("on disk: %s", got)
	}
	for _, n := range []string{"001", "002", "003"} {
		was = moved(was, store.PathToID("batman (2016)/batman "+n+".cbz"), store.PathToID("Batman (2016)/BATMAN "+n+".cbz"))
	}
	was = moved(was, "batman 00", "BATMAN 00", "batman (2016)", "Batman (2016)")
	wantDump(t, srv.Store, was)
	scanAgain(t, srv, root)
	wantDump(t, srv.Store, was)

	// Another comic's name is taken, in any capitals such a disk ignores.
	if code, _ := askRename(t, srv.HandleRenameComic, "/", store.PathToID("Batman (2016)/BATMAN 001.cbz"), "BATMAN 002"); code != 409 {
		t.Errorf("took another comic's name: %d", code)
	}
}

// slowScan starts a scan that stops when it reads the folder at dir, until the
// returned function is called.
func slowScan(t *testing.T, srv *Server, root, dir string) (carryOn func()) {
	t.Helper()
	real := readComicDir
	inside, goOn, done := make(chan bool), make(chan bool), make(chan error, 1)
	readComicDir = func(d string) ([]os.DirEntry, error) {
		entries, err := real(d)
		if d == dir {
			inside <- true
			<-goOn
		}
		return entries, err
	}
	go func() { done <- ScanLibrary([]string{root}, srv.Store, srv.CoverDir, srv.Admin.ScanState) }()
	<-inside
	return func() {
		close(goOn)
		if err := <-done; err != nil {
			t.Error(err)
		}
		readComicDir = real
	}
}

func TestRenameWaitsForAScan(t *testing.T) {
	wait := holdFilesWait
	t.Cleanup(func() { holdFilesWait = wait })
	root := t.TempDir()
	addComic(t, root, "Batman/Batman 001.cbz", "a")
	addComic(t, root, "Batman/Batman 002.cbz", "b")
	addComic(t, root, "Saga/Saga 001.cbz", "c")
	srv := scanned(t, root)
	srv.ComicDirs = []string{root}
	srv.Admin = &admin.Admin{Store: srv.Store, ScanState: admin.NewScanState()}
	fillRows(t, srv.Store)
	exec(t, srv, `UPDATE reading_progress SET total_pages = (SELECT size FROM issues WHERE id = comic_id)`)
	exec(t, srv, `UPDATE bookmarks SET note = 'here ' || comic_id`)
	if err := srv.Store.SaveRenameTemplates(map[string]string{"default": "Issue {number}", "hc": "Issue {number}"}); err != nil {
		t.Fatal(err)
	}
	was := dumpRows(t, srv.Store)
	renames := []func() (int, map[string]any){
		func() (int, map[string]any) { return askRename(t, srv.HandleRenameFolder, "/", "batman", "Batman (2016)") },
		func() (int, map[string]any) {
			return askRename(t, srv.HandleRenameComic, "/", store.PathToID("Saga/Saga 001.cbz"), "Saga 1")
		},
		func() (int, map[string]any) { return askRename(t, srv.HandleApplyTemplate, "/", "batman", "") },
	}

	// A long scan: refused, with nothing changed.
	holdFilesWait = 100 * time.Millisecond
	carryOn := slowScan(t, srv, root, filepath.Join(root, "Saga"))
	for i, r := range renames {
		if code, out := r(); code != 503 || !strings.Contains(out["error"].(string), "scanning") {
			t.Errorf("rename %d during a scan: %d %v", i, code, out)
		}
	}
	// A preview changes nothing, so it doesn't wait.
	if code, _ := askRename(t, srv.HandleApplyTemplate, "/?dry_run=1", "batman", ""); code != 200 {
		t.Errorf("preview: %d", code)
	}
	carryOn()
	wantDump(t, srv.Store, was)

	// A short one: done after it, and nothing is lost.
	holdFilesWait = time.Minute
	carryOn = slowScan(t, srv, root, filepath.Join(root, "Saga"))
	got := make(chan int, 1)
	go func() { code, _ := renames[0](); got <- code }()
	select {
	case code := <-got:
		t.Fatalf("renamed during the scan: %d", code)
	case <-time.After(200 * time.Millisecond):
	}
	carryOn()
	if code := <-got; code != 200 {
		t.Fatalf("rename: %d", code)
	}
	if code, out := renames[1](); code != 200 {
		t.Fatalf("rename: %d %v", code, out)
	}
	scanAgain(t, srv, root)
	wantIs(t, srv, "Batman (2016)/Batman 001.cbz", "Batman/Batman 001.cbz", "batman-2016")
	wantIs(t, srv, "Batman (2016)/Batman 002.cbz", "Batman/Batman 002.cbz", "batman-2016")
	wantIs(t, srv, "Saga/Saga 1.cbz", "Saga/Saga 001.cbz", "saga")
	if cover := countOf(t, srv, `SELECT COUNT(*) FROM series WHERE cover_path = 'Saga/Saga 1.cbz'`); cover != 1 {
		t.Error("the series' cover has the comic's old name")
	}
}

// The other way round: a scan that starts during a rename waits for it.
func TestScanWaitsForARename(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Batman/Batman 001.cbz", "a")
	srv := scanned(t, root)
	srv.ComicDirs = []string{root}
	srv.Admin = &admin.Admin{Store: srv.Store, ScanState: admin.NewScanState()}
	if !srv.Admin.BeginRename() {
		t.Fatal("can't rename")
	}
	if srv.Admin.BeginRename() || srv.Admin.BeginWriteback() {
		t.Error("two at once")
	}
	done := make(chan error, 1)
	go func() { done <- ScanLibrary([]string{root}, srv.Store, srv.CoverDir, srv.Admin.ScanState) }()
	select {
	case <-done:
		t.Fatal("scanned during a rename")
	case <-time.After(100 * time.Millisecond):
	}
	srv.Admin.EndRename()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !srv.Admin.BeginWriteback() || srv.Admin.BeginRename() {
		t.Error("renaming while details are written into files")
	}
}

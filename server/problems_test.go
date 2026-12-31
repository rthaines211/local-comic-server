package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// asks for something of a comic and returns the status, code and text.
func problemOf(t *testing.T, srv *Server, rel, what string) (status int, code, text string) {
	t.Helper()
	w := get(srv.NewRouter(), "/comics/"+pathToID(rel)+what)
	var b struct{ Error, Code string }
	json.Unmarshal(w.Body.Bytes(), &b)
	return w.Code, b.Code, b.Error
}

func scanStatus(t *testing.T, srv *Server) (s admin.ScanSnapshot) {
	t.Helper()
	if srv.Admin == nil {
		srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	}
	w := get(srv.NewRouter(), "/library/refresh/status")
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return s
}

func TestWhyAComicWontOpen(t *testing.T) {
	archive.SetCBRCacheDir(t.TempDir())
	t.Cleanup(func() { archive.SetCBRCacheDir("") })
	srv, root := newTestServer(t), t.TempDir()
	at := func(rel string) string { return filepath.Join(root, rel) }
	put := func(rel string, data []byte) {
		os.MkdirAll(filepath.Dir(at(rel)), 0o755)
		if err := os.WriteFile(at(rel), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copyFixture(t, "test.cbz", at("Good/Good 001.cbz"))
	copyFixture(t, "rar5-locked.cbr", at("Bad/Bad 001.cbr"))
	copyFixture(t, "locked.pdf", at("Bad/Bad 002.pdf"))
	copyFixture(t, "odd.cb7", at("Bad/Bad 003.cb7"))
	put("Bad/Bad 004.cbz", nil)
	put("Bad/Bad 005.cbz", []byte("<html>404</html>"))
	put("Bad/Bad 006.cbr", make([]byte, 9000))
	addComic(t, root, "Good/Good 002.cbz", "x") // has a page
	want := map[string]string{
		"Bad/Bad 001.cbr": archive.Locked,
		"Bad/Bad 002.pdf": archive.Locked,
		"Bad/Bad 003.cb7": archive.Unsupported,
		"Bad/Bad 004.cbz": archive.Empty,
		"Bad/Bad 005.cbz": archive.Damaged,
		"Bad/Bad 006.cbr": archive.Damaged,
	}
	mustScan(t, srv, root)

	for rel, code := range want {
		for what, status := range map[string]int{"/info": 500, "/pages/0": 500, "/cover": 500, "/manifest": 500, "/pages/0/thumbnail": 500} {
			gotStatus, got, text := problemOf(t, srv, rel, what)
			if gotStatus != status || got != code || text != problemTexts[code] || text == "" {
				t.Errorf("%s%s: %d %q %q, want %d %q", rel, what, gotStatus, got, text, status, code)
			}
		}
	}

	// The status names the same ones.
	check := func(want map[string]string) {
		t.Helper()
		s := scanStatus(t, srv)
		got := map[string]string{}
		for _, c := range s.UnreadableComics {
			rel, _ := filepath.Rel(root, c.Path)
			got[rel] = c.Code
			if c.Text == "" || c.ID != pathToID(rel) || c.SeriesID != "bad" {
				t.Errorf("%+v", c)
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) || s.UnreadableComicCount != len(want) {
			t.Errorf("status: %v (%d), want %v", got, s.UnreadableComicCount, want)
		}
	}
	check(want)

	// A good copy takes the place of one, and another breaks.
	copyFixture(t, "test.cbz", at("Bad/Bad 005.cbz"))
	os.Remove(at("Bad/Bad 004.cbz"))
	mustScan(t, srv, root)
	delete(want, "Bad/Bad 005.cbz")
	delete(want, "Bad/Bad 004.cbz")
	check(want)

	// Not while the folder is offline.
	store.SetOfflineRoots([]string{root})
	t.Cleanup(func() { store.SetOfflineRoots(nil) })
	check(map[string]string{})
}

// A comic with nothing in it opens with its details, as before, and says why
// there is nothing to read.
func TestComicWithoutPages(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComics(t, root, "S/S 001.cbz")
	if err := os.WriteFile(filepath.Join(root, "S", "S 001.cbz"), []byte("PK\x05\x06"+strings.Repeat("\x00", 18)), 0o644); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	w := get(srv.NewRouter(), "/comics/"+pathToID("S/S 001.cbz")+"/info")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"page_count":0`) {
		t.Errorf("info: %d %s", w.Code, w.Body)
	}
	for what, status := range map[string]int{"/info": 200, "/pages/0": 404} {
		if got, code, _ := problemOf(t, srv, "S/S 001.cbz", what); got != status || code != archive.Empty {
			t.Errorf("%s: %d %q", what, got, code)
		}
	}
}

func TestGoodComicHasNoCode(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	copyFixture(t, "test.cbz", filepath.Join(root, "S", "S 001.cbz"))
	mustScan(t, srv, root)
	if status, code, text := problemOf(t, srv, "S/S 001.cbz", "/info"); status != 200 || code != "" || text != "" {
		t.Errorf("info: %d %q %q", status, code, text)
	}
	if status, code, text := problemOf(t, srv, "S/S 001.cbz", "/pages/99"); status != 404 || code != "" || text == "" {
		t.Errorf("a page past the end: %d %q %q", status, code, text)
	}
	if status, code, _ := problemOf(t, srv, "S/Never 001.cbz", "/info"); status != 404 || code != "" {
		t.Errorf("a comic that never was: %d %q", status, code)
	}
	if s := scanStatus(t, srv); len(s.UnreadableComics) != 0 || s.UnreadableComics == nil {
		t.Errorf("%v", s.UnreadableComics)
	}
}

func TestDriveAwayOrFileGone(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComics(t, root, "Saga/Saga 001.cbz", "Saga/Saga 002.cbz", "NAS/Beta/Beta 001.cbz")
	devs, nas := fakeDevices(t), filepath.Join(root, "NAS")
	devs[nas] = 7
	mustScan(t, srv, root)
	want := func(rel, code string) {
		t.Helper()
		for _, what := range []string{"/info", "/pages/0", "/download"} {
			if status, got, text := problemOf(t, srv, rel, what); status != 404 || got != code || text != problemTexts[code] {
				t.Errorf("%s%s: %d %q %q, want %q", rel, what, status, got, text, code)
			}
		}
	}
	os.Remove(filepath.Join(root, "Saga", "Saga 001.cbz"))
	want("Saga/Saga 001.cbz", missing)
	emptyDir(t, nas)
	want("NAS/Beta/Beta 001.cbz", missing) // the share is there, without it
	delete(devs, nas)
	want("NAS/Beta/Beta 001.cbz", driveAway)
	want("Saga/Saga 001.cbz", missing)
	emptyDir(t, root)
	want("Saga/Saga 002.cbz", driveAway)
	os.RemoveAll(root)
	want("Saga/Saga 002.cbz", driveAway)
}

// One bad page in a comic that opens.
func TestDamagedPage(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	path := filepath.Join(root, "S", "S 001.cbz")
	copyFixture(t, "test.cbz", path)
	b, _ := os.ReadFile(path)
	i := slices.Index(b[30:], 'P') // the second file's header
	clear(b[30+i : 30+i+8])
	os.WriteFile(path, b, 0o644)
	mustScan(t, srv, root)
	bad := 0
	for p := range 3 {
		status, code, _ := problemOf(t, srv, "S/S 001.cbz", fmt.Sprintf("/pages/%d", p))
		if status == 200 {
			continue
		}
		if bad++; status != 404 || code != damagedPage {
			t.Errorf("page %d: %d %q", p, status, code)
		}
	}
	if bad == 0 {
		t.Error("no page was damaged")
	}
}

// What isn't the comic's fault isn't blamed on it.
func TestWhyNotTheServer(t *testing.T) {
	path := filepath.Join("..", "archive", "testdata", "test.cbz")
	for err, want := range map[error]string{
		&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}: diskFull,
		&os.PathError{Op: "open", Path: "x", Err: syscall.EMFILE}:  "",
	} {
		if got := whyNot(path, err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

// A library scanned by an older version is looked at once, and then left alone.
func TestOlderLibraryIsCheckedForUnreadableComics(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addDamaged(t, root, 1)
	addComics(t, root, "Good/Good 001.cbz")
	mustScan(t, srv, root)
	mustExec(t, srv.Store, `UPDATE issue_file_dates SET problem = NULL`)
	if n := len(scanStatus(t, srv).UnreadableComics); n != 0 {
		t.Fatalf("%d before", n)
	}
	if err := ReadFileDetails(srv.Store, func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	if n := len(scanStatus(t, srv).UnreadableComics); n != 1 {
		t.Errorf("%d after", n)
	}
	if left, err := srv.Store.ListUnreadFiles(); err != nil || len(left) != 0 {
		t.Errorf("still to read: %v, %v", left, err)
	}
}

// Every code has words.
func TestProblemTexts(t *testing.T) {
	for _, code := range []string{archive.Damaged, archive.Locked, archive.Empty, archive.TooLarge, archive.Unsupported, archive.Slow,
		driveAway, missing, noAccess, diskFull, damagedPage} {
		if problemText(code, "x.cbz") == "" {
			t.Errorf("no words for %s", code)
		}
	}
	if problemText(archive.Locked, "x.epub") == problemText(archive.Locked, "x.cbz") {
		t.Error("a store's lock is no password")
	}
}

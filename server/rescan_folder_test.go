package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

func TestScanOneFolder(t *testing.T) {
	srv, first, second := newTestServer(t), t.TempDir(), t.TempDir()
	ss := admin.NewScanState()
	addComic(t, first, "Saga/Saga 001.cbz", "a")
	addComic(t, first, "Hellboy 001.cbz", "h")
	addComic(t, second, "Monstress/Monstress 001.cbz", "b")
	addComic(t, second, "Descender/Descender 001.cbz", "d")
	dirs := []string{first, second}
	scan := func(folder string, want admin.FolderScan) {
		t.Helper()
		if err := RescanFolder(dirs, srv.Store, srv.CoverDir, ss, folder); err != nil && !want.Failed {
			t.Fatal(err)
		}
		want.Path = folder
		if got := *ss.Snapshot().FolderScan; got != want || ss.IsScanning() {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
	scan(first, admin.FolderScan{WholeLibrary: true, NewIssues: 4}) // nothing was scanned yet
	whole := ss.LastScan()
	found := *ss.Snapshot().Found

	addComic(t, first, "Saga/Saga 002.cbz", "a2")
	addComic(t, first, "Paper Girls/Paper Girls 001.cbz", "p")
	addComic(t, first, "Mister X 001.cbz", "x")
	addComic(t, second, "Monstress/Monstress 002.cbz", "b2")
	os.RemoveAll(filepath.Join(second, "Descender"))
	scan(first, admin.FolderScan{NewIssues: 3})
	have := strings.Join(library(t, srv.Store), "\n")
	for _, name := range []string{"Saga 002", "Paper Girls 001", "Mister X 001", "Hellboy 001", "Monstress 001", "Descender 001"} {
		if !strings.Contains(have, name) {
			t.Errorf("%s isn't there:\n%s", name, have)
		}
	}
	if strings.Contains(have, "Monstress 002") {
		t.Error("the other folder was read too")
	}
	if snap := ss.Snapshot(); !snap.LastScanAt.Equal(whole) || *snap.Found != found || len(snap.SkippedFolders) > 0 {
		t.Errorf("what is known of the last whole scan changed: %+v", snap)
	}

	// A series that goes on in the other folder.
	scan(second, admin.FolderScan{WholeLibrary: true, NewIssues: 1}) // Descender is gone
	addComic(t, second, "Saga/Saga 003.cbz", "a3")
	scan(second, admin.FolderScan{WholeLibrary: true, NewIssues: 1})
	if n := howMany(t, srv, "saga"); n != 3 {
		t.Errorf("Saga has %d", n)
	}
	addComic(t, first, "Saga/Saga 004.cbz", "a4")
	scan(first, admin.FolderScan{WholeLibrary: true, NewIssues: 1})

	// A comic that moved over keeps its reading place.
	id := idOf(t, srv, "monstress", "Monstress 002.cbz")
	srv.Store.UpsertProgress(store.Progress{ComicID: id, CurrentPage: 4, TotalPages: 9})
	os.Rename(filepath.Join(second, "Monstress"), filepath.Join(first, "Monstress"))
	if err := RescanFolder(dirs, srv.Store, srv.CoverDir, ss, first); err != nil {
		t.Fatal(err)
	}
	if !ss.Snapshot().FolderScan.WholeLibrary {
		t.Error("a moved comic was taken for a new one")
	}
	if p := placeOf(t, srv.Store, idOf(t, srv, "monstress", "Monstress 002.cbz")); p != "4/9" {
		t.Errorf("the reading place is %s", p)
	}

	// The other drive is away: its series stay.
	addComic(t, second, "Bone/Bone 001.cbz", "bone")
	mustScan(t, srv, dirs...)
	store.SetOfflineRoots([]string{second})
	t.Cleanup(func() { store.SetOfflineRoots(nil) })
	addComic(t, first, "Usagi/Usagi 001.cbz", "u")
	scan(first, admin.FolderScan{NewIssues: 1})
	if howMany(t, srv, "bone") != 1 {
		t.Error("the series of the drive that is away is gone")
	}
}

func TestScanFolderRequest(t *testing.T) {
	srv, root, other := newTestServer(t), t.TempDir(), t.TempDir()
	srv.ComicDirs = []string{root, other}
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	asked, free := "", true
	srv.RescanFolder = func(dir string) bool { asked = dir; return free }
	srv.Rescan = func() { t.Error("the whole library is scanned") }
	post := func(dir string) int {
		return call(t, srv, http.MethodPost, "/library/refresh?folder="+url.QueryEscape(dir), "", nil)
	}
	if c := post(root + "/"); c != 202 || asked != root {
		t.Errorf("%d %q", c, asked)
	}
	if c := post(t.TempDir()); c != 404 {
		t.Errorf("a folder that isn't in LCS: %d", c)
	}
	free = false
	if c := post(root); c != 409 {
		t.Errorf("while scanning: %d", c)
	}
	store.SetOfflineRoots([]string{other})
	t.Cleanup(func() { store.SetOfflineRoots(nil) })
	if c := post(other); c != 503 {
		t.Errorf("away: %d", c)
	}
}

func TestStopAScan(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	ss := admin.NewScanState()
	srv.Admin = &admin.Admin{ScanState: ss}
	stop := func() int { return call(t, srv, http.MethodDelete, "/library/refresh", "", nil) }
	if c := stop(); c != 409 {
		t.Errorf("without a scan: %d", c)
	}
	addComic(t, root, "Gone/Gone 001.cbz", "g")
	scan := func() error { return ScanLibrary([]string{root}, srv.Store, srv.CoverDir, ss) }
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	at := ss.LastScan()
	os.RemoveAll(filepath.Join(root, "Gone"))
	for i := range 40 {
		addComic(t, root, fmt.Sprintf("Series %[1]d/Series %[1]d 001.cbz", i+10), fmt.Sprint(i, "s"))
	}
	SetScanFileDelay(20 * time.Millisecond)
	defer SetScanFileDelay(0)
	done := make(chan error)
	go func() { done <- scan() }()
	for ss.Snapshot().Scanned < 3 {
		time.Sleep(time.Millisecond)
	}
	if c := stop(); c != 202 {
		t.Errorf("stop: %d", c)
	}
	if err := <-done; !errors.Is(err, ErrScanStopped) {
		t.Fatal(err)
	}
	snap := ss.Snapshot()
	if !snap.Stopped || snap.IsScanning || snap.LastScanError != "" || !snap.LastScanAt.Equal(at) {
		t.Errorf("%+v", snap)
	}
	have := library(t, srv.Store)
	if len(have) < 4 || len(have) > 20 || !slices.ContainsFunc(have, func(s string) bool { return strings.Contains(s, "Gone 001") }) {
		t.Errorf("after the stop:\n%s", strings.Join(have, "\n"))
	}
	SetScanFileDelay(0)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	if have = library(t, srv.Store); len(have) != 40 || ss.Snapshot().Stopped {
		t.Errorf("after the next scan:\n%s", strings.Join(have, "\n"))
	}
}

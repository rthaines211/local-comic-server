package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

func TestBinsAndSystemFoldersStayOut(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComics(t, root, "Saga/Saga 001.cbz", "Saga/@eaDir/Saga 001.cbz/Saga 001.cbz",
		"#recycle/Old/Old 001.cbz", "@Recycle/Old/Old 001.cbz", "$RECYCLE.BIN/S-1-5/$R1.cbz",
		"System Volume Information/x/x 001.cbz", "lost+found/y/y 001.cbz",
		"#1 Hits/Hits 001.cbz", "@Work/Work 001.cbz", "Recycled Heroes/Heroes 001.cbz")
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz", "1-hits: Hits 001.cbz", "work: Work 001.cbz", "recycled-heroes: Heroes 001.cbz")

	w := httptest.NewRecorder()
	srv.HandleBrowse(w, httptest.NewRequest("GET", "/browse?path=", nil))
	var items []BrowseItem
	if err := json.NewDecoder(w.Body).Decode(&items); err != nil || len(items) != 4 {
		t.Errorf("browse: %+v, %v", items, err)
	}
}

// An older version listed what is in the bin. It leaves for good, and takes its
// place along when it is put back.
func TestSeriesInABinLeaves(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	bin := filepath.Join(root, "#recycle")
	delete(systemFolders, "#recycle")
	defer func() { systemFolders["#recycle"] = true }()
	addComics(t, root, "Saga/Saga 001.cbz", "#recycle/Old/Old 001.cbz", "#recycle/Old/Old 002.cbz")
	mustScan(t, srv, root)
	addUserRows(t, srv.Store)
	systemFolders["#recycle"] = true
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz")
	if back, err := srv.Store.RestoreReturned(func(string) bool { return true }); err != nil || len(back) != 1 {
		t.Fatalf("not kept: %v, %v", back, err)
	}
	mustScan(t, srv, root)
	if err := restoreReturned(srv.Store, nil); err != nil {
		t.Fatal(err)
	}
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz") // else it comes back in every scan
	if err := os.Rename(filepath.Join(bin, "Old"), filepath.Join(root, "Old")); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	wantRows(t, srv.Store, "old", 2)
}

func TestLinkedFolders(t *testing.T) {
	srv, root, other := newTestServer(t), t.TempDir(), t.TempDir()
	addComics(t, root, "Alpha/Alpha 001.cbz", ".store/Gamma/Gamma 001.cbz", "Delta/Delta 001.cbz", "Delta/Volume 2/Delta 002.cbz")
	addComics(t, other, "Beta/Beta 001.cbz", "Beta/Volume 2/Beta 002.cbz", "Shelf/One/One 001.cbz", "Shelf/Two/Two 001.cbz")
	link(t, filepath.Join(other, "Beta"), filepath.Join(root, "Beta"))
	link(t, filepath.Join(other, "Shelf"), filepath.Join(root, "Shelf"))
	link(t, filepath.Join(other, "Shelf"), filepath.Join(root, "Shelf again"))
	link(t, filepath.Join(root, ".store", "Gamma"), filepath.Join(root, "Gamma"))
	// What must not be followed: loops, what is listed already, and nothing.
	link(t, filepath.Join(root, "Alpha"), filepath.Join(root, "Alpha too"))
	link(t, root, filepath.Join(root, "Alpha", "up"))
	link(t, "/", filepath.Join(root, "everything"))
	link(t, filepath.Dir(root), filepath.Join(root, "above"))
	link(t, "self", filepath.Join(root, "self"))
	link(t, filepath.Join(other, "gone"), filepath.Join(root, "gone"))
	link(t, "..", filepath.Join(other, "Shelf", "One", "loop"))

	want := []string{"alpha: Alpha 001.cbz", "beta: Beta 002.cbz, Beta 001.cbz",
		"delta: Delta 002.cbz, Delta 001.cbz", // the same folders, not linked
		"gamma: Gamma 001.cbz",
		"shelf--one: One 001.cbz", "shelf--two: Two 001.cbz"}
	for range 2 {
		if snap := mustScan(t, srv, root); len(snap.UnreadableFolders) != 0 {
			t.Errorf("unreadable: %q", snap.UnreadableFolders)
		}
		wantLibrary(t, srv.Store, want...)
	}
	// It opens, and shows when browsing.
	if p, err := srv.resolveComicPath(store.PathToID("Beta/Beta 001.cbz")); err != nil || p != filepath.Join(root, "Beta", "Beta 001.cbz") {
		t.Errorf("%s, %v", p, err)
	}
	w := httptest.NewRecorder()
	srv.HandleBrowse(w, httptest.NewRequest("GET", "/browse?path=", nil))
	if !strings.Contains(w.Body.String(), `"name":"Beta","type":"dir"`) || strings.Contains(w.Body.String(), `"gone"`) {
		t.Errorf("browse: %s", w.Body)
	}
}

// Two library folders, one with a link into the other, whichever is first.
func TestLinkIntoAnotherLibraryFolder(t *testing.T) {
	srv, a, b := newTestServer(t), t.TempDir(), t.TempDir()
	addComics(t, a, "Alpha/Alpha 001.cbz")
	addComics(t, b, "Beta/Beta 001.cbz")
	link(t, filepath.Join(b, "Beta"), filepath.Join(a, "Shortcut"))
	link(t, b, filepath.Join(a, "All of b"))
	mustScan(t, srv, a, b)
	wantLibrary(t, srv.Store, "alpha: Alpha 001.cbz", "beta: Beta 001.cbz")
	mustScan(t, srv, b, a)
	wantLibrary(t, srv.Store, "alpha: Alpha 001.cbz", "beta: Beta 001.cbz")

	// With b offline the link doesn't list it under another name.
	store.SetOfflineRoots([]string{b})
	defer store.SetOfflineRoots(nil)
	mustScan(t, srv, a, b)
	wantLibrary(t, srv.Store, "alpha: Alpha 001.cbz", "beta: Beta 001.cbz")
}

// The same where the library folder's own path goes through a link, as all in
// /tmp does on a Mac.
func TestLinkIntoALinkedLibraryFolder(t *testing.T) {
	srv, a, real := newTestServer(t), t.TempDir(), t.TempDir()
	addComics(t, a, "Alpha/Alpha 001.cbz")
	addComics(t, real, "Beta/Beta 001.cbz")
	b := filepath.Join(t.TempDir(), "Comics")
	link(t, real, b)
	link(t, real, filepath.Join(a, "All of b"))
	mustScan(t, srv, a, b)
	wantLibrary(t, srv.Store, "alpha: Alpha 001.cbz", "beta: Beta 001.cbz")

	store.SetOfflineRoots([]string{b})
	defer store.SetOfflineRoots(nil)
	mustScan(t, srv, a, b)
	wantLibrary(t, srv.Store, "alpha: Alpha 001.cbz", "beta: Beta 001.cbz")
}

// The drive that a link leads to goes away: the link leads nowhere, or to the
// empty folder the drive was mounted on.
func TestLinkedDriveGone(t *testing.T) {
	for what, c := range map[string]struct{ device, folderLeft bool }{
		"another drive, folder gone": {true, false},
		"another drive, empty":       {true, true},
		"same drive, folder gone":    {false, false},
	} {
		t.Run(what, func(t *testing.T) {
			srv, root, drive := newTestServer(t), t.TempDir(), filepath.Join(t.TempDir(), "Drive")
			at := filepath.Join(root, "NAS")
			devs := fakeDevices(t)
			if c.device {
				devs[at] = 7
			}
			addComics(t, root, "Alpha/Alpha 001.cbz")
			addComics(t, drive, "Beta/Beta 001.cbz", "Beta/Beta 002.cbz")
			link(t, drive, at)
			mustScan(t, srv, root)
			addUserRows(t, srv.Store)

			if err := os.RemoveAll(drive); err != nil {
				t.Fatal(err)
			}
			delete(devs, at)
			if c.folderLeft {
				if err := os.Mkdir(drive, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				snap := mustScan(t, srv, root)
				wantRows(t, srv.Store, "nas--beta", 2)
				if !slices.Equal(snap.UnreadableFolders, []string{at}) {
					t.Errorf("unreadable folders %q", snap.UnreadableFolders)
				}
			}

			// The user takes the link away.
			if err := os.Remove(at); err != nil {
				t.Fatal(err)
			}
			mustScan(t, srv, root)
			wantLibrary(t, srv.Store, "alpha: Alpha 001.cbz")

			// And puts it back, with the drive.
			addComics(t, drive, "Beta/Beta 001.cbz", "Beta/Beta 002.cbz")
			link(t, drive, at)
			mustScan(t, srv, root)
			wantRows(t, srv.Store, "nas--beta", 2)
		})
	}
}

func TestLcsignoreKeepsAFolderOut(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComics(t, root, "Saga/Saga 001.cbz", "Private/Diary/Diary 001.cbz", "Private/Diary 002.cbz", "Old/Old 001.cbz")
	mustScan(t, srv, root)
	addUserRows(t, srv.Store)
	all := library(t, srv.Store)

	mark := filepath.Join(root, "Private", ".lcsignore")
	os.WriteFile(mark, nil, 0o644)
	os.WriteFile(filepath.Join(root, "Old", ".lcsignore.txt"), nil, 0o644) // as TextEdit saves it
	for range 3 {                                                          // and it doesn't come back by itself
		mustScan(t, srv, root)
		wantLibrary(t, srv.Store, "saga: Saga 001.cbz")
	}
	why := func(path string) notListed {
		t.Helper()
		out, err := srv.whyNotListed(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, p := range []string{"Private", "Private/Diary", "Private/Diary/Diary 001.cbz", "Old/Old 001.cbz"} {
		if got := why(filepath.Join(root, p)); got.Code != whyIgnored || !strings.Contains(got.Text, ".lcsignore") {
			t.Errorf("%s: %+v", p, got)
		}
	}
	w := httptest.NewRecorder()
	srv.HandleBrowse(w, httptest.NewRequest("GET", "/browse?path=", nil))
	if body := w.Body.String(); strings.Contains(body, "Private") || !strings.Contains(body, "Saga") {
		t.Errorf("browse: %s", body)
	}

	os.Remove(mark)
	os.Remove(filepath.Join(root, "Old", ".lcsignore.txt"))
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, all...)
	var places int
	srv.Store.DB().QueryRow(`SELECT COUNT(*) FROM reading_progress p JOIN issues i ON i.id = p.comic_id`).Scan(&places)
	if places != 4 {
		t.Errorf("%d reading places came back, want 4", places)
	}
}

func TestLcsignoreInOddPlaces(t *testing.T) {
	srv, root, other, away := newTestServer(t), t.TempDir(), t.TempDir(), t.TempDir()
	addComics(t, root, "Saga/Saga 001.cbz", "Dir/Dir 001.cbz")
	addComics(t, other, "Batman/Batman 001.cbz")
	addComics(t, away, "Linked/Linked 001.cbz")
	os.WriteFile(filepath.Join(other, ".lcsignore"), nil, 0o644) // a whole comics folder
	os.WriteFile(filepath.Join(away, "Linked", ".lcsignore"), nil, 0o644)
	link(t, filepath.Join(away, "Linked"), filepath.Join(root, "Linked"))
	os.Mkdir(filepath.Join(root, "Dir", ".lcsignore"), 0o755) // a folder says nothing
	mustScan(t, srv, root, other)
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz", "dir: Dir 001.cbz")
}

func TestScanReadsEachFolderOnce(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComics(t, root, "Loose 001.cbz", "Saga/Saga 001.cbz", "DC/Batman/Batman 001.cbz", "DC/Batman/Vol 2/Batman 002.cbz")
	if err := os.Mkdir(filepath.Join(root, "Empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	real, reads := readComicDir, map[string]int{}
	readComicDir = func(dir string) ([]os.DirEntry, error) { reads[dir]++; return real(dir) }
	t.Cleanup(func() { readComicDir = real })
	mustScan(t, srv, root)
	if len(reads) != 6 {
		t.Errorf("read %d folders, want 6: %v", len(reads), reads)
	}
	for dir, n := range reads {
		if n != 1 {
			t.Errorf("%s was read %d times", dir, n)
		}
	}
}

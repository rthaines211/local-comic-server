package server

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// onADrive is a server whose comics folder is on another disk than its own
// files, with one comic in it.
func onADrive(t *testing.T, fixture, comic string) (*Server, string) {
	t.Helper()
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	was, free := deviceOf, freeSpace
	deviceOf = func(path string) (uint64, bool) {
		if inside(path, root) {
			return 2, true
		}
		return 1, true
	}
	freeSpace = func(string) (int64, bool) { return 100 << 30, true }
	t.Cleanup(func() { deviceOf, freeSpace = was, free })
	srv.CoverDir = t.TempDir()
	srv.Reading = NewReadingCopies(filepath.Join(t.TempDir(), "reading"), 1<<30)
	t.Cleanup(func() { srv.Reading.making.Wait() })
	copyFixture(t, fixture, filepath.Join(root, comic))
	return srv, filepath.Join(root, comic)
}

func filesIn(dir string) (names []string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// The folder is pulled away mid comic: every page still loads, all that a device
// asks when it opens the comic does too, and also after a restart.
func TestComicStaysReadableWithoutItsDrive(t *testing.T) {
	for _, c := range []struct{ fixture, comic string }{
		{"test.cbz", "Made Up/Made Up 001.cbz"},
		{"rar5.cbr", "Made Up/Made Up 001.cbr"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			archive.SetCBRCacheDir(t.TempDir())
			t.Cleanup(func() { archive.SetCBRCacheDir("") })
			srv, path := onADrive(t, c.fixture, c.comic)
			h, id := srv.NewRouter(), pathToID(c.comic)
			a, err := archive.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			n := a.PageCount()
			a.Close()
			if n < 2 {
				t.Fatalf("%d pages is no test", n)
			}
			var asks []string
			for i := range n {
				asks = append(asks, fmt.Sprintf("/pages/%d", i), fmt.Sprintf("/pages/%d/thumbnail", i))
			}
			asks = append(asks, "/info", "/manifest")
			want := map[string]string{}
			for _, ask := range asks {
				w := get(h, "/comics/"+id+ask)
				if w.Code != 200 {
					t.Fatalf("%s: %d %s", ask, w.Code, w.Body)
				}
				want[ask] = w.Body.String() + w.Header().Get("ETag")
			}
			srv.Reading.making.Wait()

			if err := os.Rename(srv.ComicDirs[0], srv.ComicDirs[0]+" away"); err != nil {
				t.Fatal(err)
			}
			check := func(when string) {
				t.Helper()
				for _, ask := range asks {
					w := get(h, "/comics/"+id+ask)
					if w.Code != 200 || w.Body.String()+w.Header().Get("ETag") != want[ask] {
						t.Errorf("%s: %s: %d, or another answer", when, ask, w.Code)
					}
				}
			}
			check("away")

			// LCS starts the server again without the drive.
			store.SetOfflineRoots(srv.ComicDirs)
			t.Cleanup(func() { store.SetOfflineRoots(nil) })
			letGo(path)
			srv.Reading = NewReadingCopies(srv.Reading.dir, 1<<30)
			check("after a restart")

			// Taken out of the library: no longer for anyone.
			srv.ComicDirs = []string{t.TempDir()}
			if w := get(h, "/comics/"+id+"/pages/0"); w.Code == 200 {
				t.Error("a comic of a removed folder is still sent")
			}
		})
	}
}

// Once the copy is there the file is closed, so its drive can be ejected.
func TestDriveIsFreeOnceTheCopyIsMade(t *testing.T) {
	srv, path := onADrive(t, "test.cbz", "Made Up/Made Up 001.cbz")
	h, id := srv.NewRouter(), pathToID("Made Up/Made Up 001.cbz")
	get(h, "/comics/"+id+"/pages/0")
	srv.Reading.making.Wait()
	get(h, "/comics/"+id+"/pages/1")
	archiveMu.Lock()
	defer archiveMu.Unlock()
	if archiveCache[path] != nil {
		t.Error("the comic on the drive is still open")
	}
}

func TestSwappedComicIsNotReadFromTheCopy(t *testing.T) {
	srv, path := onADrive(t, "test.cbz", "Made Up/Made Up 001.cbz")
	h, id := srv.NewRouter(), pathToID("Made Up/Made Up 001.cbz")
	get(h, "/comics/"+id+"/pages/0")
	srv.Reading.making.Wait()
	later := time.Now().Add(time.Hour)
	os.Chtimes(path, later, later)
	if p, isCopy, err := srv.comicToRead(id); err != nil || isCopy || p != path {
		t.Errorf("read from %s (%v)", p, err)
	}
	if left := filesIn(srv.Reading.dir); len(left) != 0 {
		t.Errorf("the old copy stays: %v", left)
	}
	get(h, "/comics/"+id+"/pages/0")
	srv.Reading.making.Wait()
	if _, isCopy, _ := srv.comicToRead(id); !isCopy {
		t.Error("the new file wasn't copied")
	}
}

func TestReadingCopiesKeepToTheirLimits(t *testing.T) {
	const size = 1000
	srv, _ := onADrive(t, "test.cbz", "A/A 1.cbz")
	root := srv.ComicDirs[0]
	read := func(n int) {
		path := filepath.Join(root, fmt.Sprintf("%d.cbz", n))
		os.WriteFile(path, make([]byte, size), 0o644)
		srv.Reading.want(fmt.Sprint(n), &cachedArchive{path: path, stamp: fileStamp(path)})
		srv.Reading.making.Wait()
	}
	kept := func() string {
		var out []string
		for n := range 9 {
			if _, _, ok := srv.Reading.of(fmt.Sprint(n)); ok {
				out = append(out, fmt.Sprint(n))
			}
		}
		return strings.Join(out, " ")
	}
	srv.Reading.max = 2 * size
	read(1)
	read(2)
	srv.Reading.of("1") // read again: 2 is the oldest now
	read(3)
	if got := kept(); got != "1 3" {
		t.Errorf("kept %q", got)
	}
	srv.Reading.max = size - 1
	read(4)
	srv.Reading.max = 2 * size
	freeSpace = func(string) (int64, bool) { return readingCopyLeave + size - 1, true }
	read(5)
	if got := kept(); strings.ContainsAny(got, "45") {
		t.Errorf("no room, but kept %q", got)
	}

	srv.Reading.sweep(time.Now().Add(readingCopyStays - time.Minute))
	if kept() == "" {
		t.Error("gone too early")
	}
	srv.Reading.sweep(time.Now().Add(readingCopyStays + time.Minute))
	if left := filesIn(srv.Reading.dir); len(left) != 0 {
		t.Errorf("still there: %v", left)
	}
}

// Nothing is copied from the disk the copies are on.
func TestComicOnThisDiskIsNotCopied(t *testing.T) {
	srv, _ := onADrive(t, "test.cbz", "Made Up/Made Up 001.cbz")
	deviceOf = func(string) (uint64, bool) { return 1, true }
	get(srv.NewRouter(), "/comics/"+pathToID("Made Up/Made Up 001.cbz")+"/pages/0")
	srv.Reading.making.Wait()
	if left := filesIn(srv.Reading.dir); len(left) != 0 {
		t.Errorf("copied: %v", left)
	}
}

// What a stopped server left behind and no longer knows goes at the start.
func TestReadingCopiesLeftovers(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"part-123", "orphan.cbz", "bad.json"} {
		os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644)
	}
	NewReadingCopies(dir, 1)
	if left := filesIn(dir); len(left) != 0 {
		t.Errorf("still there: %v", left)
	}
}

// LCS gets a comic's first page ready when its series is looked at. The comic
// is copied off its drive only once someone reads it.
func TestPageGotReadyAheadMakesNoCopy(t *testing.T) {
	srv, _ := onADrive(t, "test.cbz", "Made Up/Made Up 001.cbz")
	h, id := srv.NewRouter(), pathToID("Made Up/Made Up 001.cbz")
	ask := func(ahead bool) {
		t.Helper()
		r := httptest.NewRequest("GET", "/comics/"+id+"/pages/0", nil)
		if ahead {
			r.Header.Set("Sec-Purpose", "prefetch")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		srv.Reading.making.Wait()
	}
	ask(true)
	if got := filesIn(srv.Reading.dir); len(got) != 0 {
		t.Errorf("copied before anyone read it: %v", got)
	}
	ask(false)
	if got := filesIn(srv.Reading.dir); len(got) == 0 {
		t.Error("no copy of the comic being read")
	}
}

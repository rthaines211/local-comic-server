package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/cache"
)

func openEntry(t *testing.T, path string) *cachedArchive {
	t.Helper()
	c, err := getArchive(path)
	if err != nil {
		t.Fatal(err)
	}
	c.release()
	return c
}

// A drive that went away and came back leaves the open file broken, though the
// comic is there again.
func TestLostFileIsOpenedAgain(t *testing.T) {
	srv, comic := newTestServer(t), "Made Up/Made Up 001.cbz"
	copyFixture(t, "test.cbz", filepath.Join(srv.ComicDirs[0], comic))
	srv.CoverDir = t.TempDir()
	path := filepath.Join(srv.ComicDirs[0], comic)
	h, id := srv.NewRouter(), pathToID(comic)
	lose := func() { openEntry(t, path).reader.Close() }

	for _, what := range []string{"/pages/0", "/pages/0/thumbnail", "/cover", "/pages/0"} {
		lose()
		if w := get(h, "/comics/"+id+what); w.Code != 200 || w.Body.Len() == 0 {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
	}
	lose()
	if w := get(h, "/comics/"+id+"/pages/99"); w.Code != 404 {
		t.Errorf("a page past the end: %d", w.Code)
	}
}

// While the drive is away its pages fail, and nothing of that is kept.
func TestPagesLoadOnceTheFileIsBack(t *testing.T) {
	srv, comic := newTestServer(t), "Made Up/Made Up 001.cbz"
	copyFixture(t, "test.cbz", filepath.Join(srv.ComicDirs[0], comic))
	path := filepath.Join(srv.ComicDirs[0], comic)
	h, id := srv.NewRouter(), pathToID(comic)

	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := get(h, "/comics/"+id+"/manifest").Body.String()
	srv.Cache = cache.NewLRU(10)

	openEntry(t, path).reader.Close()
	os.WriteFile(path, nil, 0o644) // there, but it can't be opened
	if w := get(h, "/comics/"+id+"/pages/0"); w.Code == 200 {
		t.Fatal("read a page of a file that is away")
	}
	get(h, "/comics/"+id+"/manifest")
	away, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	os.WriteFile(path, good, 0o644)
	os.Chtimes(path, away.ModTime(), away.ModTime())
	if w := get(h, "/comics/"+id+"/pages/0"); w.Code != 200 {
		t.Errorf("back again: %d %s", w.Code, w.Body)
	}
	if got := get(h, "/comics/"+id+"/manifest").Body.String(); got != want {
		t.Errorf("manifest = %s, want %s", got, want)
	}
}

// The unpacked pages of a CBR can be cleared while it is open.
func TestClearedCBRPagesAreUnpackedAgain(t *testing.T) {
	dir := t.TempDir()
	archive.SetCBRCacheDir(dir)
	t.Cleanup(func() { archive.SetCBRCacheDir("") })
	srv := newTestServer(t)
	copyFixture(t, "rar5.cbr", filepath.Join(srv.ComicDirs[0], "Made Up", "Made Up 001.cbr"))
	h, id := srv.NewRouter(), pathToID("Made Up/Made Up 001.cbr")

	if w := get(h, "/comics/"+id+"/pages/0"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	unpacked, _ := os.ReadDir(dir)
	if len(unpacked) != 1 {
		t.Fatalf("unpacked to %d folders", len(unpacked))
	}
	os.RemoveAll(filepath.Join(dir, unpacked[0].Name()))
	if w := get(h, "/comics/"+id+"/pages/1"); w.Code != 200 {
		t.Errorf("after clearing: %d %s", w.Code, w.Body)
	}
}

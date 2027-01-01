package server

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// bigComic writes a CBZ of two large pages.
func bigComic(t *testing.T, path string, page []byte) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for i := range 2 {
		w, _ := zw.Create(fmt.Sprintf("%03d.jpg", i))
		w.Write(page)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func bigPage(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 900, 1200))
	for i := range img.Pix {
		img.Pix[i] = byte(i * i >> 7)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// openIn counts the files this process holds open below dir.
func openIn(t *testing.T, dir string) int {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, fd := range fds {
		if to, err := os.Readlink("/proc/self/fd/" + fd.Name()); err == nil && strings.HasPrefix(to, dir) {
			n++
		}
	}
	return n
}

func waitOpen(t *testing.T, dir string, want int) {
	t.Helper()
	n := 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if n = openIn(t, dir); n <= want {
			return
		}
	}
	t.Errorf("%d comics open, want %d", n, want)
}

func TestFirstCoverIsSmall(t *testing.T) {
	page := bigPage(t)
	for _, saved := range []bool{true, false} {
		srv := newTestServer(t)
		if saved {
			srv.CoverDir = t.TempDir()
		}
		bigComic(t, filepath.Join(srv.ComicDirs[0], "Saga", "Saga 001.cbz"), page)
		mustScan(t, srv, srv.ComicDirs[0])
		os.Remove(filepath.Join(srv.CoverDir, "series_saga.jpg"))
		h := srv.NewRouter()
		for _, path := range []string{"/comics/" + pathToID("Saga/Saga 001.cbz") + "/cover", "/library/saga/cover"} {
			first, second := get(h, path), get(h, path)
			if first.Code != 200 || first.Header().Get("Content-Type") != "image/jpeg" {
				t.Fatalf("%s: %d %s", path, first.Code, first.Header().Get("Content-Type"))
			}
			if !bytes.Equal(first.Body.Bytes(), second.Body.Bytes()) {
				t.Errorf("%s: %d bytes, then %d", path, first.Body.Len(), second.Body.Len())
			}
			if c, err := jpeg.DecodeConfig(first.Body); err != nil || c.Width != coverWidth || c.Height != 933 {
				t.Errorf("%s: %v %v", path, c, err)
			}
		}
	}
}

func TestCoverOfOtherPictures(t *testing.T) {
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	h := srv.NewRouter()
	img := image.NewPaletted(image.Rect(0, 0, 600, 900), color.Palette{color.Black, color.White})
	var g, p bytes.Buffer
	gif.Encode(&g, img, nil)
	png.Encode(&p, img)
	for name, c := range map[string]struct {
		page  []byte
		small bool
	}{"gif": {g.Bytes(), true}, "png": {p.Bytes(), true}, "none": {[]byte("not a picture"), false}} {
		bigComic(t, filepath.Join(srv.ComicDirs[0], name, "1.cbz"), c.page)
		rec := get(h, "/comics/"+pathToID(name+"/1.cbz")+"/cover")
		if rec.Code != 200 {
			t.Fatalf("%s: %d", name, rec.Code)
		}
		if small := !bytes.Equal(rec.Body.Bytes(), c.page); small != c.small {
			t.Errorf("%s: small %v", name, small)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(srv.CoverDir, ".saving*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestManyCoversLeaveNoComicOpen(t *testing.T) {
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	root, page := srv.ComicDirs[0], bigPage(t)
	const n = 300
	for i := range n {
		bigComic(t, filepath.Join(root, "Saga", fmt.Sprintf("Saga %03d.cbz", i)), page)
	}
	h := srv.NewRouter()
	var wg sync.WaitGroup
	most := 0
	done := make(chan bool)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := get(h, "/comics/"+pathToID(fmt.Sprintf("Saga/Saga %03d.cbz", i))+"/cover"); rec.Code != http.StatusOK {
				t.Errorf("cover %d: %d", i, rec.Code)
			}
		}()
	}
	go func() { wg.Wait(); close(done) }()
	for busy := true; busy; {
		select {
		case <-done:
			busy = false
		case <-time.After(2 * time.Millisecond):
			if runtime.GOOS == "linux" { // openIn skips elsewhere: not with covers still asked for
				most = max(most, openIn(t, root))
			}
		}
	}
	// A file being closed while the next one opens counts too.
	if most > coversAtOnce*3 {
		t.Errorf("%d comics open at once", most)
	}
	waitOpen(t, root, 0)
}

func TestOnlyAFewComicsStayOpen(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	h := srv.NewRouter()
	const n = 30
	for i := range n {
		rel := fmt.Sprintf("Saga/Saga %03d.cbz", i)
		copyFixture(t, "test.cbz", filepath.Join(root, rel))
		if rec := get(h, "/comics/"+pathToID(rel)+"/pages/0"); rec.Code != 200 {
			t.Fatal(rec.Code)
		}
	}
	waitOpen(t, root, openComics)
	if got := openIn(t, root); got != openComics {
		t.Errorf("%d stay open, want %d", got, openComics)
	}
	// The ones read last are those.
	archiveMu.Lock()
	defer archiveMu.Unlock()
	if archiveCache[filepath.Join(root, "Saga", "Saga 029.cbz")] == nil {
		t.Error("the comic read last isn't open")
	}
}

func TestComicIsLetGoWithNobodyReading(t *testing.T) {
	defer func(d time.Duration) { openComicFor = d }(openComicFor)
	openComicFor = 150 * time.Millisecond
	srv := newTestServer(t)
	root, rel := srv.ComicDirs[0], "Saga/Saga 001.cbz"
	copyFixture(t, "test.cbz", filepath.Join(root, rel))
	h := srv.NewRouter()
	read := func() {
		t.Helper()
		if rec := get(h, "/comics/"+pathToID(rel)+"/pages/0"); rec.Code != 200 {
			t.Fatal(rec.Code)
		}
	}
	read()
	if n := openIn(t, root); n != 1 {
		t.Fatalf("%d open while reading", n)
	}
	waitOpen(t, root, 0)
	read()

	// One in use isn't closed under its reader, however long that takes.
	c, err := getArchive(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * openComicFor)
	if n := openIn(t, root); n != 1 {
		t.Errorf("%d open while in use", n)
	}
	c.release()
	waitOpen(t, root, 0)
}

// Everything asked of one comic by many at once, while others push it out.
func TestOpenComicsUnderLoad(t *testing.T) {
	defer func(d time.Duration) { openComicFor = d }(openComicFor)
	openComicFor = time.Millisecond
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	h := srv.NewRouter()
	const n = 12
	for i := range n {
		copyFixture(t, "test.cbz", filepath.Join(root, fmt.Sprintf("Saga/%03d.cbz", i)))
	}
	var wg sync.WaitGroup
	for w := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 60 {
				id := pathToID(fmt.Sprintf("Saga/%03d.cbz", (w*7+i)%n))
				for _, path := range []string{"/pages/1", "/info", "/cover", "/manifest"} {
					if rec := get(h, "/comics/"+id+path); rec.Code != 200 {
						t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
					}
				}
			}
		}()
	}
	wg.Wait()
	waitOpen(t, root, 0)
}

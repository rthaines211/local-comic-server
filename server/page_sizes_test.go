package server

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/cache"
	"github.com/rthaines211/gutter-server/internal/testpdf"
)

// writeCBZOf writes a comic of these pages.
func writeCBZOf(t *testing.T, path string, pages ...[]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for i, p := range pages {
		w, _ := zw.Create(fmt.Sprintf("%02d.png", i))
		w.Write(p)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// The page sizes of a comic are measured once, also when the server starts again.
func TestPageSizesAreKept(t *testing.T) {
	srv, comic := newTestServer(t), "Made Up/Made Up 001.cbz"
	path := filepath.Join(srv.ComicDirs[0], comic)
	copyFixture(t, "test.cbz", path)
	srv.CoverDir = t.TempDir()
	h, id := srv.NewRouter(), pathToID(comic)
	ask := func() string {
		w := get(h, "/comics/"+id+"/manifest")
		if w.Code != 200 {
			return ""
		}
		return w.Body.String()
	}
	restart := func() {
		srv.Cache = cache.NewLRU(10)
		archiveMu.Lock()
		if c := archiveCache[path]; c != nil {
			c.dropLocked()
		}
		archiveMu.Unlock()
	}
	want := ask()
	if !strings.Contains(want, `"width"`) || strings.Contains(want, "zoom") {
		t.Fatalf("manifest %q", want)
	}

	// Nothing in the file can be read now, and only its size and date are asked.
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	was, _ := os.Stat(path)
	os.WriteFile(path, make([]byte, len(good)), 0o644)
	os.Chtimes(path, was.ModTime(), was.ModTime())
	restart()
	if got := ask(); got != want {
		t.Errorf("after a restart: %q, want %q", got, want)
	}

	// Another file under that name is measured.
	restart()
	writeCBZOf(t, path, pngBytes(t, 70, 90))
	if got := ask(); !strings.Contains(got, `{"width":70,"height":90}`) {
		t.Errorf("a new file has the old one's sizes: %q", got)
	}
	restart()
	if got := ask(); !strings.Contains(got, `{"width":70,"height":90}`) {
		t.Errorf("the new file after a restart: %q", got)
	}

	// What was kept can be damaged.
	restart()
	os.WriteFile(filepath.Join(srv.pageThumbDir(id), sizesFile), []byte("{"), 0o644)
	if got := ask(); !strings.Contains(got, `"width":70`) {
		t.Errorf("after damage: %q", got)
	}
}

// A page of a PDF can be had sharper; one of another comic is what it is.
func TestSharperPDFPage(t *testing.T) {
	_, _, get := scanPDFs(t, func(dir string) {
		os.Mkdir(filepath.Join(dir, "Planet"), 0o755)
		testpdf.Write(t, filepath.Join(dir, "Planet", "Planet 001.pdf"),
			testpdf.Page{W: 400, H: 600, R: 1}, testpdf.Page{W: 800, H: 600, B: 1})
		writeCBZOf(t, filepath.Join(dir, "Planet", "Planet 002.cbz"), pngBytes(t, 70, 90))
	})
	size := func(path string) (int, int) {
		t.Helper()
		w := get(path)
		cfg, _, err := image.DecodeConfig(w.Body)
		if w.Code != 200 || err != nil {
			t.Fatalf("%s: status %d, %v", path, w.Code, err)
		}
		return cfg.Width, cfg.Height
	}
	pdf := "/comics/" + pathToID("Planet/Planet 001.pdf")
	for range 2 { // drawn, then kept
		if w, h := size(pdf + "/pages/0?zoom=2"); w != 4096 || h != 6144 {
			t.Errorf("sharper: %dx%d", w, h)
		}
	}
	if w, h := size(pdf + "/pages/0"); w != 2048 || h != 3072 {
		t.Errorf("the page itself: %dx%d", w, h)
	}
	// A spread is large already, and gets as much as there is room for.
	if w, h := size(pdf + "/pages/1?zoom=2"); w <= 4096 || w*h > 26<<20+w+h {
		t.Errorf("a sharper spread: %dx%d", w, h)
	}
	if w := get(pdf + "/pages/9?zoom=2"); w.Code != 404 {
		t.Errorf("a page past the end: %d", w.Code)
	}
	plain, sharp := get(pdf+"/pages/0").Header().Get("ETag"), get(pdf+"/pages/0?zoom=2").Header().Get("ETag")
	if plain == sharp || plain == "" {
		t.Error("a device can't tell the two apart")
	}

	var m struct{ Zoom int }
	json.Unmarshal(get(pdf+"/manifest").Body.Bytes(), &m)
	if m.Zoom != 2 {
		t.Errorf("a PDF's manifest says zoom %d", m.Zoom)
	}
	cbz := "/comics/" + pathToID("Planet/Planet 002.cbz")
	if w, h := size(cbz + "/pages/0?zoom=2"); w != 70 || h != 90 {
		t.Errorf("a CBZ's page: %dx%d", w, h)
	}
}

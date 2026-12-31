package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// A folder of every kind: each is listed, with a cover, its pages and their
// picture type.
func TestEveryKindOfComic(t *testing.T) {
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	dir := filepath.Join(srv.ComicDirs[0], "Mixed (2020)")
	os.MkdirAll(dir, 0o755)
	page, err := os.ReadFile("../archive/testdata/page.avif")
	if err != nil {
		t.Fatal(err)
	}
	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	for _, name := range []string{"1.avif", "2.avif", "3.avif"} {
		w, _ := zw.Create(name)
		w.Write(page)
	}
	zw.Close()
	os.WriteFile(filepath.Join(dir, "Mixed 001.cbz"), zipped.Bytes(), 0o644)
	kinds := map[string]string{ // file -> picture type
		"Mixed 001.cbz": "image/avif",
		"Mixed 002.cb7": "image/jpeg",
		"Mixed 003.cbt": "image/jpeg",
		"Mixed 004.cbz": "image/jpeg", // a 7z
	}
	for name, from := range map[string]string{"Mixed 002.cb7": "solid.cb7", "Mixed 003.cbt": "ustar.cbt", "Mixed 004.cbz": "copy.cb7"} {
		b, err := os.ReadFile("../archive/testdata/" + from)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, name), b, 0o644)
	}
	comics, err := listComics(dir)
	if err != nil || len(comics) != len(kinds) {
		t.Fatalf("listed %v, %v", comics, err)
	}
	get := func(h func(w *httptest.ResponseRecorder), what string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h(w)
		if w.Code != 200 {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
		return w
	}
	for name, kind := range kinds {
		id := pathToID("Mixed (2020)/" + name)
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", id)
		r.SetPathValue("num", "2")
		if w := get(func(w *httptest.ResponseRecorder) { srv.HandleComicPage(w, r) }, name+" page"); w.Header().Get("Content-Type") != kind {
			t.Errorf("%s: page is %s", name, w.Header().Get("Content-Type"))
		}
		w := get(func(w *httptest.ResponseRecorder) { srv.HandleComicCover(w, r) }, name+" cover")
		if cfg, format, err := image.DecodeConfig(bytes.NewReader(w.Body.Bytes())); err != nil || format != "jpeg" || cfg.Width != thumbnailWidth {
			t.Errorf("%s: cover %s %v %v", name, format, cfg, err)
		}
		get(func(w *httptest.ResponseRecorder) { srv.HandlePageThumbnail(w, r) }, name+" thumbnail")
		var m struct{ Pages []manifestPage }
		w = get(func(w *httptest.ResponseRecorder) { srv.HandleComicManifest(w, r) }, name+" manifest")
		if json.Unmarshal(w.Body.Bytes(), &m); len(m.Pages) != 3 || m.Pages[2] != (manifestPage{400, 600}) {
			t.Errorf("%s: sizes %v", name, m.Pages)
		}
		if m, ok := extractMetadataAndCover(filepath.Join(dir, name), filepath.Join(srv.CoverDir, "x.jpg")); !ok {
			t.Errorf("%s: scan failed, %v", name, m)
		}
	}
}

// Reading places of a comic whose ending is wrong stay, and it doesn't hold up
// the one-time passes over page numbers.
func TestMigratePageOrderWrongEnding(t *testing.T) {
	srv := newTestServer(t)
	path := filepath.Join(srv.ComicDirs[0], "S/a.cbz")
	os.MkdirAll(filepath.Dir(path), 0o755)
	b, _ := os.ReadFile("../archive/testdata/copy.cb7")
	os.WriteFile(path, b, 0o644)
	id := pathToID("S/a.cbz")
	srv.Store.UpsertProgress(store.Progress{ComicID: id, CurrentPage: 1, TotalPages: 3})
	srv.MigratePageOrder()
	if done, _ := srv.Store.MigrationDone(pageOrderMigration); !done {
		t.Error("the pass didn't finish")
	}
	if p, _ := srv.Store.GetProgress(id); p.CurrentPage != 1 {
		t.Errorf("page %d", p.CurrentPage)
	}
}

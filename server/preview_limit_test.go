package server

import (
	"archive/zip"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/cache"
)

func previewsOf(t *testing.T, srv *Server, id string, size int, age time.Duration) string {
	t.Helper()
	dir := srv.pageThumbDir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "0.jpg"), make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	os.Chtimes(dir, at, at)
	return dir
}

func there(dir string) bool { _, err := os.Stat(dir); return err == nil }

func TestPagePreviewsHaveALimit(t *testing.T) {
	srv, id, _ := thumbSetup(t, "m.cbz", [][]byte{pngBytes(t, 600, 900), pngBytes(t, 600, 900)})
	if w := getThumb(srv, id, "0"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	mine := srv.pageThumbDir(id)
	lastYear := time.Now().Add(-365 * 24 * time.Hour)
	os.Chtimes(mine, lastYear, lastYear)
	getThumb(srv, id, "0") // looked at, so it isn't the oldest any more

	oldest := previewsOf(t, srv, "a", 4000, 3*time.Hour)
	older := previewsOf(t, srv, "b", 4000, 2*time.Hour)
	recent := previewsOf(t, srv, "c", 4000, time.Hour)
	other := filepath.Join(pageThumbsRoot(srv.CoverDir), "someone's")
	os.MkdirAll(other, 0o755)

	trimPagePreviews(srv.CoverDir, 1<<20)
	if !there(oldest) {
		t.Fatal("removed under the limit")
	}
	trimPagePreviews(srv.CoverDir, 9000+dirSize(mine))
	if there(oldest) || !there(older) || !there(recent) || !there(mine) || !there(other) {
		t.Errorf("left: oldest %v older %v recent %v mine %v other %v", there(oldest), there(older), there(recent), there(mine), there(other))
	}
	trimPagePreviews(srv.CoverDir, 0) // what someone looks at now stays
	if there(older) || there(recent) || !there(mine) {
		t.Errorf("left: older %v recent %v mine %v", there(older), there(recent), there(mine))
	}

	// Saving one more looks after the limit by itself.
	for srv.previews.trimming.Load() { // for the first one
		time.Sleep(time.Millisecond)
	}
	old := pagePreviewsMax
	defer func() { pagePreviewsMax = old }()
	pagePreviewsMax = 5000
	srv.previews.counted.Store(false)
	oldest = previewsOf(t, srv, "a", 6000, time.Hour)
	getThumb(srv, id, "1")
	for range 500 {
		if !there(oldest) && !srv.previews.trimming.Load() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if there(oldest) || !there(mine) {
		t.Error("the limit wasn't kept")
	}
}

func dirSize(dir string) (n int64) {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		fi, _ := f.Info()
		n += fi.Size()
	}
	return n
}

func TestPreviewIsServedWhenItCantBeSaved(t *testing.T) {
	srv, id, _ := thumbSetup(t, "m.cbz", [][]byte{pngBytes(t, 600, 900)})
	os.WriteFile(filepath.Join(srv.CoverDir, "page_thumbs"), nil, 0o644) // in the way
	if w := getThumb(srv, id, "0"); w.Code != 200 || w.Body.Len() == 0 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("status %d, %d bytes", w.Code, w.Body.Len())
	}
}

func TestFoldersAreChapters(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, entries ...string) string {
		f, _ := os.Create(filepath.Join(dir, name))
		zw := zip.NewWriter(f)
		for _, e := range entries {
			w, _ := zw.Create(e)
			if e == "ComicInfo.xml" {
				w.Write([]byte(`<ComicInfo><Pages><Page Image="1" Bookmark="Mine"/></Pages></ComicInfo>`))
			} else {
				w.Write(pngBytes(t, 6, 9))
			}
		}
		zw.Close()
		f.Close()
		return pathToID(name)
	}
	srv := &Server{ComicDirs: []string{dir}, CoverDir: t.TempDir(), Cache: cache.NewLRU(10)}
	info := func(id string) string {
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("id", id)
		w := httptest.NewRecorder()
		srv.HandleComicInfo(w, req)
		var got struct {
			Chapters json.RawMessage `json:"chapters"`
		}
		json.Unmarshal(w.Body.Bytes(), &got)
		return string(got.Chapters)
	}
	pages := []string{"Chapter 10/1.png", "Chapter 10/2.png", "Chapter 2/1.png", "Chapter 2/2.png"}
	if got, want := info(write("a.cbz", pages...)), `[{"page":0,"title":"Chapter 2"},{"page":2,"title":"Chapter 10"}]`; got != want {
		t.Errorf("chapters %s, want %s", got, want)
	}
	if got, want := info(write("b.cbz", append(pages, "ComicInfo.xml")...)), `[{"page":1,"title":"Mine"}]`; got != want {
		t.Errorf("with bookmarks: %s, want %s", got, want)
	}
	if got := info(write("c.cbz", "1.png", "2.png")); got != "" {
		t.Errorf("without folders: %s", got)
	}
}

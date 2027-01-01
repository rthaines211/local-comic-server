package server

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/cache"
)

// A book of six issues has six chapters after a scan, by its folders or by the names of
// its pages. One issue has none.
func TestSixIssuesAreSixChapters(t *testing.T) {
	srv := newTestServer(t)
	root := t.TempDir()
	srv.ComicDirs, srv.CoverDir, srv.Cache = []string{root}, t.TempDir(), cache.NewLRU(50)
	page := pngBytes(t, 6, 9)
	for book, format := range map[string]string{
		"Saga Book One": "Saga %03d-%03d.png",
		"Saga Folders":  "Saga Folders/Saga %03d/%03d.png",
		"Saga 001":      "Saga 001 (%[1]d00)-%[2]d.png",
	} {
		issues := 6
		if book == "Saga 001" {
			issues = 1
		}
		if err := os.MkdirAll(filepath.Join(root, book), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(root, book, book+".cbz"))
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		for issue := range issues {
			for p := range 5 {
				w, _ := zw.Create(fmt.Sprintf(format, issue+1, p+1))
				w.Write(page)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	mustScan(t, srv, root)

	chapters := func(book string) []struct {
		Page  int
		Title string
	} {
		t.Helper()
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", pathToID(book+"/"+book+".cbz"))
		w := httptest.NewRecorder()
		srv.HandleComicInfo(w, r)
		var got struct {
			Chapters []struct {
				Page  int
				Title string
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: %d %s", book, w.Code, w.Body)
		}
		return got.Chapters
	}
	for _, book := range []string{"Saga Book One", "Saga Folders"} {
		got := chapters(book)
		if len(got) != 6 {
			t.Errorf("%s: %+v, want six chapters", book, got)
			continue
		}
		for i, c := range got {
			if c.Page != i*5 || c.Title != fmt.Sprintf("Saga %03d", i+1) {
				t.Errorf("%s: chapter %d = %+v", book, i+1, c)
			}
		}
	}
	if got := chapters("Saga 001"); len(got) != 0 {
		t.Errorf("one issue: %+v", got)
	}
}

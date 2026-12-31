package server

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/server/admin"
)

// adminServer is a server with the browser pages, as main makes it.
func adminServer(t *testing.T) (srv *Server, root string) {
	t.Helper()
	srv, root = coverServer(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("comic_dirs:\n  - "+root+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv.Admin, err = admin.New(srv.Store, srv.Cache, cfg.ComicDirs, srv.CoverDir, "", 0, nil, admin.NewScanState())
	if err != nil {
		t.Fatal(err)
	}
	srv.Admin.Config = cfg
	return srv, root
}

func TestAddedFolderOpensWithoutRestart(t *testing.T) {
	srv, root := adminServer(t)
	added := t.TempDir()
	page := picture(t, 60, 90, red)
	writeZipOf(t, filepath.Join(root, "Saga", "Saga 001.cbz"), "1.jpg", page)
	writeZipOf(t, filepath.Join(added, "Paper Girls", "Paper Girls 001.cbz"), "1.jpg", page)
	router := srv.NewRouter()
	form := func(path, dir string) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(url.Values{"dir": {dir}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		if router.ServeHTTP(rec, req); rec.Code != http.StatusSeeOther {
			t.Fatalf("%s %s: %d %s", path, dir, rec.Code, rec.Body)
		}
		if err := ScanLibrary(srv.comicDirs(), srv.Store, srv.CoverDir, nil); err != nil {
			t.Fatal(err)
		}
	}
	form("/_admin/config/add-dir", added+"/")
	id := pathToID("Paper Girls/Paper Girls 001.cbz")
	for _, url := range []string{"/library/paper-girls", "/comics/" + id + "/pages/0", "/comics/" + id + "/info", "/comics/" + id + "/cover", "/browse?path=Paper+Girls"} {
		if rec := get(router, url); rec.Code != 200 || url[1] == 'b' && !strings.Contains(rec.Body.String(), "001.cbz") {
			t.Errorf("%s: %d %s", url, rec.Code, rec.Body)
		}
	}
	form("/_admin/config/remove-dir", added)
	if rec := get(router, "/comics/"+id+"/pages/0"); rec.Code != 404 {
		t.Errorf("a page of a folder that was taken out: %d", rec.Code)
	}
	if rec := get(router, "/comics/"+pathToID("Saga/Saga 001.cbz")+"/pages/0"); rec.Code != 200 {
		t.Errorf("the other folder: %d", rec.Code)
	}
}

func TestNoOtherSiteCanShowOurPages(t *testing.T) {
	srv, _ := adminServer(t)
	srv.AuthOff, srv.Password = false, "pw"
	router := srv.NewRouter()
	for _, path := range []string{"/", "/_admin/", "/_admin/config", "/_admin/scanner", "/_admin/static/app.js", "/library", "/healthz", "/nowhere"} {
		for _, pw := range []string{"pw", "wrong"} {
			req := httptest.NewRequest("GET", path, nil)
			req.SetBasicAuth("x", pw)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			h := rec.Header()
			if !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") || h.Get("X-Frame-Options") != "DENY" ||
				h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "same-origin" {
				t.Errorf("%s (%d): %v", path, rec.Code, h)
			}
			if pw == "pw" && strings.HasPrefix(path, "/_admin") && rec.Code != 200 {
				t.Errorf("%s: %d", path, rec.Code)
			}
		}
	}
}

func TestSeriesCoverIsMadeAgainAfterARename(t *testing.T) {
	srv, root := coverServer(t)
	for i, c := range []byte{1, 2} {
		page := picture(t, 600, 900, red)
		if i == 1 {
			page = picture(t, 600, 900, blue)
		}
		writeZipOf(t, filepath.Join(root, "Saga", fmt.Sprintf("Saga 00%d.cbz", c)), "1.jpg", page)
	}
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("PUT", "/comics/"+pathToID("Saga/Saga 001.cbz")+"/rename", bytes.NewReader([]byte(`{"name":"Saga #1"}`)))
	rec := httptest.NewRecorder()
	if srv.NewRouter().ServeHTTP(rec, req); rec.Code != 200 {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	saved := filepath.Join(srv.CoverDir, "series_saga.jpg")
	for range 2 {
		if err := os.Remove(saved); err != nil { // the second time: it was saved again
			t.Fatal(err)
		}
		wantCover(t, srv, "/library/saga/cover", "red 600x900")
	}
}

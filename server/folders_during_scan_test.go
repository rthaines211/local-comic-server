package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A folder comes and goes while the library is scanned and read. Run with -race
// it finds a part that reads the list of folders while another changes it.
func TestFoldersChangeDuringAScan(t *testing.T) {
	srv, root := adminServer(t)
	page := picture(t, 60, 90, red)
	for i := range 12 {
		writeZipOf(t, filepath.Join(root, fmt.Sprintf("Saga %02d", i), "Saga 001.cbz"), "1.jpg", page)
	}
	comesAndGoes := t.TempDir()
	writeZipOf(t, filepath.Join(comesAndGoes, "Paper Girls", "Paper Girls 001.cbz"), "1.jpg", page)
	router := srv.NewRouter()
	scan := func() {
		if err := ScanLibrary(srv.Admin.Config.Snapshot().ComicDirs, srv.Store, srv.CoverDir, srv.Admin.ScanState); err != nil {
			t.Errorf("scan: %v", err)
		}
	}
	form := func(path string) {
		req := httptest.NewRequest("POST", path, strings.NewReader(url.Values{"dir": {comesAndGoes}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		if router.ServeHTTP(rec, req); rec.Code != http.StatusSeeOther {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}

	stop := make(chan struct{})
	var readers sync.WaitGroup
	saga := pathToID("Saga 00/Saga 001.cbz")
	for _, path := range []string{"/healthz", "/library", "/browse?path=", "/library/refresh/status", "/admin/dirs",
		"/_admin/", "/_admin/config", "/comics/" + saga + "/pages/0", "/comics/" + pathToID("Paper Girls/Paper Girls 001.cbz") + "/info"} {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					get(router, path)
				}
			}
		})
	}
	var changing sync.WaitGroup
	changing.Go(func() {
		for range 6 {
			form("/_admin/config/add-dir")
			form("/_admin/config/remove-dir")
		}
	})
	for range 4 {
		scan()
	}
	changing.Wait()
	close(stop)
	readers.Wait()

	scan()
	if srv.Admin.ScanState.Snapshot().LastScanError != "" {
		t.Error(srv.Admin.ScanState.Snapshot().LastScanError)
	}
	if rec := get(router, "/library/paper-girls"); rec.Code != 404 {
		t.Errorf("the folder is gone, its series isn't: %d", rec.Code)
	}
	if rec := get(router, "/comics/"+saga+"/pages/0"); rec.Code != 200 {
		t.Errorf("a comic of the folder that stayed: %d", rec.Code)
	}
}

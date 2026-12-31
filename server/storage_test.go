package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

func storageServer(t *testing.T) (srv *Server, ask func(method, body string) (int, StorageReport)) {
	t.Helper()
	srv = newTestServer(t)
	srv.CoverDir = t.TempDir()
	cache := t.TempDir()
	archive.SetCBRCacheDir(cache)
	t.Cleanup(func() { archive.SetCBRCacheDir(""); archive.SetCBRCacheMaxGB(0) })
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.ComicDirs = srv.ComicDirs
	srv.Admin = &admin.Admin{Config: cfg, ScanState: admin.NewScanState()}
	h := srv.NewRouter()
	return srv, func(method, body string) (int, StorageReport) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/library/storage", strings.NewReader(body)))
		var rep StorageReport
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, rep
	}
}

// Clear empties both folders, and what was in them comes back when asked for.
func TestClearStorage(t *testing.T) {
	srv, ask := storageServer(t)
	root := srv.ComicDirs[0]
	copyFixture(t, "rar5.cbr", filepath.Join(root, "Saga", "Saga 001.cbr"))
	mustScan(t, srv, root)
	id := pathToID("Saga/Saga 001.cbr")
	h := srv.NewRouter()
	look := func() {
		t.Helper()
		for _, u := range []string{"/library/saga/cover", "/comics/" + id + "/cover", "/comics/" + id + "/pages/0", "/comics/" + id + "/pages/0/thumbnail"} {
			if w := get(h, u); w.Code != http.StatusOK || w.Body.Len() == 0 {
				t.Fatalf("%s: %d %.80s", u, w.Code, w.Body)
			}
		}
		letGo(filepath.Join(root, "Saga", "Saga 001.cbr"))
	}
	look()
	other := filepath.Join(srv.CoverDir, "mine.jpg") // not LCS's
	os.WriteFile(other, []byte("x"), 0o644)

	_, was := ask("GET", "")
	if was.Covers < 100 || was.Pages < 100 || was.LimitGB != 2 {
		t.Fatalf("%+v", was)
	}
	// Someone just looked at the small pictures, but the one who clears wants room.
	// The next pages may still be getting ready: a comic in use keeps its pages.
	code, now := ask("DELETE", "")
	for end := time.Now().Add(5 * time.Second); code == 200 && now.Pages != 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
		letGo(filepath.Join(root, "Saga", "Saga 001.cbr"))
		code, now = ask("DELETE", "")
	}
	if code != 200 || now.Covers != 1 || now.Pages != 0 {
		t.Errorf("cleared: %d %+v", code, now)
	}
	look()
	if _, now := ask("GET", ""); now.Covers < 100 || now.Pages < 100 {
		t.Errorf("not made again: %+v", now)
	}
}

// The pages of a comic that is open stay.
func TestClearStorageWhileReading(t *testing.T) {
	srv, ask := storageServer(t)
	path := filepath.Join(srv.ComicDirs[0], "Saga", "Saga 001.cbr")
	copyFixture(t, "rar5.cbr", path)
	c, err := getArchive(path)
	if err != nil {
		t.Fatal(err)
	}
	defer letGo(path)
	defer c.release()
	if _, rep := ask("DELETE", ""); rep.Pages == 0 {
		t.Error("the pages of an open comic went")
	}
	if rc, _, err := c.pageAt(0); err != nil {
		t.Error(err)
	} else {
		rc.Close()
	}
}

// A comic whose drive is away can't give its cover again.
func TestClearStorageKeepsCoversOfDrivesThatAreAway(t *testing.T) {
	srv, ask := storageServer(t)
	here, gone, offline := srv.ComicDirs[0], t.TempDir(), t.TempDir()
	srv.ComicDirs = []string{here, gone, offline}
	srv.Admin.Config.ComicDirs = srv.ComicDirs
	addComics(t, here, "Saga/Saga 001.cbz")
	addComics(t, gone, "Bone/Bone 001.cbz")
	addComics(t, offline, "Akira/Akira 001.cbz")
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, admin.NewScanState()); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"saga", "bone", "akira"} {
		os.WriteFile(filepath.Join(srv.CoverDir, store.CoverFile("series", s)), []byte("x"), 0o644)
	}
	os.WriteFile(filepath.Join(srv.CoverDir, store.CoverFile("comic", pathToID("Bone/Bone 001.cbz"))), []byte("x"), 0o644)
	if err := os.RemoveAll(filepath.Join(gone, "Bone")); err != nil { // its share isn't mounted
		t.Fatal(err)
	}
	declareOffline(t, offline)
	if code, _ := ask("DELETE", ""); code != 200 {
		t.Fatal(code)
	}
	left, _ := filepath.Glob(filepath.Join(srv.CoverDir, "*.jpg"))
	names := make([]string, len(left))
	for i, p := range left {
		names[i] = filepath.Base(p)
	}
	want := store.CoverFile("comic", pathToID("Bone/Bone 001.cbz")) + " series_akira.jpg series_bone.jpg"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("left %s, want %s", got, want)
	}
}

func TestStorageLimit(t *testing.T) {
	srv, ask := storageServer(t)
	for _, bad := range []string{`{}`, `{"limit_gb":0}`, `{"limit_gb":-1}`, `{"limit_gb":1e9}`, `nonsense`} {
		if code, _ := ask("PUT", bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, rep := ask("PUT", `{"limit_gb":5}`); code != 200 || rep.LimitGB != 5 {
		t.Errorf("%d %+v", code, rep)
	}
	again, err := config.Load(srv.Admin.Config.Path())
	if err != nil || again.CBRCacheMaxGB != 5 {
		t.Errorf("after a restart: %v %v", again.CBRCacheMaxGB, err)
	}
}

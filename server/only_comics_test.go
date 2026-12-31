package server

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func TestDownloadsServeComicsOnly(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"Saga/Saga 001.cbz", "Saga/Saga 002.CBR", "Saga/listed.zip", "Saga/taxes.zip",
		"Saga/notes.txt", "Saga/noending", "Saga/.env", "Folder.cbz/secret.txt"} {
		write(name, "what is in "+name)
	}
	srv := newTestServer(t)
	srv.ComicDirs = []string{root}
	db := srv.Store.DB()
	db.Exec(`INSERT INTO series(id,name,folder_path) VALUES('s','s','Saga')`)
	if _, err := db.Exec(`INSERT INTO issues(id,series_id,filename) VALUES(?,'s','listed.zip')`, store.PathToID("Saga/listed.zip")); err != nil {
		t.Fatal(err)
	}
	h := srv.NewRouter()
	for path, want := range map[string]int{
		"Saga/Saga 001.cbz": 200, "Saga/Saga 002.CBR": 200, "Saga/listed.zip": 200,
		"Saga/taxes.zip": 404, "Saga/notes.txt": 404, "Saga/noending": 404, "Saga/.env": 404,
		"Folder.cbz": 404, "Folder.cbz/secret.txt": 404, "Saga": 404, ".": 404,
		"../x.cbz": 404,
	} {
		for _, route := range []string{"/comics/%/download", "/opds/download/%"} {
			req := httptest.NewRequest("GET", strings.Replace(route, "%", store.PathToID(path), 1), nil)
			req.SetBasicAuth("x", srv.Password)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != want {
				t.Errorf("%s of %s: %d, want %d", route, path, rec.Code, want)
			}
			if rec.Code != http.StatusOK && strings.Contains(rec.Body.String(), "what is in") {
				t.Errorf("%s of %s gave the file", route, path)
			}
		}
	}
}

func TestDownloadNames(t *testing.T) {
	// As KOReader reads it (opdsbrowser.lua).
	koreader := regexp.MustCompile(`filename="([^"]+)"`)
	for name, plain := range map[string]string{
		"Saga 001.cbz":                "Saga 001.cbz",
		`Batman "Year One".cbz`:       "Batman 'Year One'.cbz",
		"Astérix 01.cbz":              "Astérix 01.cbz",
		"ワンピース 第01巻.cbz":              "ワンピース 第01巻.cbz",
		"100% (a; b), it's = ok*.cbz": "100% (a; b), it's = ok*.cbz",
		"back\\slash\nand line.cbz":   "back_slash_and line.cbz",
	} {
		got := saveAs(name)
		if m := koreader.FindStringSubmatch(got); m == nil || m[1] != plain {
			t.Errorf("KOReader takes %q from %s", m, got)
		}
		// What browsers do: the full name, over the plain one.
		_, full, _ := strings.Cut(got, "; filename*=")
		_, params, err := mime.ParseMediaType("attachment; filename*=" + full)
		if err != nil || params["filename"] != name {
			t.Errorf("%q came back as %q (%v) from %s", name, params["filename"], err, got)
		}
		if strings.ContainsAny(got, "\r\n") {
			t.Errorf("%q breaks the header", name)
		}
	}
	if got := saveAs("caf\xe9.cbz"); !strings.HasSuffix(got, "''caf_.cbz") {
		t.Errorf("a name that isn't UTF-8: %s", got)
	}
}

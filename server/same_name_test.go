package server

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/cache"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// twoBatmans is two library folders that each hold a Batman (2016). The library
// lists b's, which has more comics.
func twoBatmans(t *testing.T) (srv *Server, a, b string) {
	t.Helper()
	a, b = t.TempDir(), t.TempDir()
	addComics(t, a, "Batman (2016)/Batman 001.cbz")
	addComics(t, b, "Batman (2016)/Batman 001.cbz", "Batman (2016)/Batman 002.cbz")
	st, err := store.NewStore(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv = &Server{ComicDirs: []string{a, b}, Store: st, Cache: cache.NewLRU(10), CoverDir: t.TempDir()}
	if err := ScanLibrary(srv.ComicDirs, st, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
	if s, err := st.GetSeries("batman-2016"); err != nil || s.FolderPath != filepath.Join(b, "Batman (2016)") {
		t.Fatalf("listed: %+v, %v", s, err)
	}
	return srv, a, b
}

func on(t *testing.T, root string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range files {
		files[i], _ = filepath.Rel(root, f)
	}
	return strings.Join(files, ", ")
}

func ask(h http.HandlerFunc, method, id, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/x", strings.NewReader(body))
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

// Each of these looked for the folder by name and changed the first one found,
// which the library doesn't show.
func TestRenamesTouchTheListedFolder(t *testing.T) {
	const untouched = "Batman (2016)/Batman 001.cbz"
	id := store.PathToID("Batman (2016)/Batman 001.cbz")
	for _, c := range []struct {
		what string
		do   func(*Server) *httptest.ResponseRecorder
		want string
	}{
		{"a comic", func(s *Server) *httptest.ResponseRecorder {
			return ask(s.HandleRenameComic, "PUT", id, `{"name": "Batman #1"}`)
		}, "Batman (2016)/Batman #1.cbz, Batman (2016)/Batman 002.cbz"},
		{"the folder", func(s *Server) *httptest.ResponseRecorder {
			return ask(s.HandleRenameFolder, "PUT", "batman-2016", `{"name": "Batman by King"}`)
		}, "Batman by King/Batman 001.cbz, Batman by King/Batman 002.cbz"},
		{"every file", func(s *Server) *httptest.ResponseRecorder {
			return ask(s.HandleApplyTemplate, "POST", "batman-2016", "")
		}, "Batman (2016)/Batman (2016) #001.cbz, Batman (2016)/Batman (2016) #002.cbz"},
	} {
		srv, a, b := twoBatmans(t)
		if w := c.do(srv); w.Code != 200 {
			t.Fatalf("%s: %d %s", c.what, w.Code, w.Body)
		}
		if got := on(t, a); got != untouched {
			t.Errorf("%s: changed the other folder: %s", c.what, got)
		}
		if got := on(t, b); got != c.want {
			t.Errorf("%s: %s, want %s", c.what, got, c.want)
		}
	}
}

// Its pages and cover come from the same place.
func TestAComicIsReadFromTheListedFolder(t *testing.T) {
	srv, a, b := twoBatmans(t)
	id := store.PathToID("Batman (2016)/Batman 001.cbz")
	if got, err := srv.resolveComicPath(id); err != nil || got != filepath.Join(b, "Batman (2016)", "Batman 001.cbz") {
		t.Errorf("%s, %v", got, err)
	}
	// Gone from there, the other is better than nothing.
	if err := os.Remove(filepath.Join(b, "Batman (2016)", "Batman 001.cbz")); err != nil {
		t.Fatal(err)
	}
	if got, err := srv.resolveComicPath(id); err != nil || got != filepath.Join(a, "Batman (2016)", "Batman 001.cbz") {
		t.Errorf("%s, %v", got, err)
	}
}

// The listed folder is gone: say so, don't rename the other one.
func TestRenameWithoutTheListedFolder(t *testing.T) {
	srv, a, b := twoBatmans(t)
	if err := os.RemoveAll(filepath.Join(b, "Batman (2016)")); err != nil {
		t.Fatal(err)
	}
	for _, w := range []*httptest.ResponseRecorder{
		ask(srv.HandleRenameFolder, "PUT", "batman-2016", `{"name": "Batman by King"}`),
		ask(srv.HandleApplyTemplate, "POST", "batman-2016", ""),
	} {
		if w.Code != http.StatusNotFound {
			t.Errorf("%d %s", w.Code, w.Body)
		}
	}
	if got := on(t, a); got != "Batman (2016)/Batman 001.cbz" {
		t.Errorf("other folder: %s", got)
	}
}

// A reader takes the page count from here, and without one it said the comic had
// no pages.
func TestComicWithUnreadableDetailsStillOpens(t *testing.T) {
	for _, xml := range []string{
		`<ComicInfo><Title>One</Title><Year>2016-06</Year></ComicInfo>`,
		`<?xml version="1.0" encoding="ISO-8859-1"?><ComicInfo><Title>One</Title></ComicInfo>`,
		`<ComicInfo><Title>Batman & Robin</Title></ComicInfo>`,
		`not xml at all <`,
	} {
		dir := t.TempDir()
		f, err := os.Create(filepath.Join(dir, "a.cbz"))
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		for name, data := range map[string]string{"1.jpg": "x", "2.jpg": "y", "ComicInfo.xml": xml} {
			w, _ := z.Create(name)
			w.Write([]byte(data))
		}
		z.Close()
		f.Close()

		srv := &Server{ComicDirs: []string{dir}, Cache: cache.NewLRU(10)}
		w := ask(srv.HandleComicInfo, "GET", pathToID("a.cbz"), "")
		var info metadata.ComicInfo
		if err := json.Unmarshal(w.Body.Bytes(), &info); w.Code != 200 || err != nil || info.PageCount != 2 {
			t.Errorf("%s: %d %s", xml, w.Code, w.Body)
		}
	}
}

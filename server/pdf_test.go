package server

import (
	"encoding/json"
	"image"
	_ "image/jpeg"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/internal/testpdf"
	"github.com/rthaines211/gutter-server/store"
)

// scanPDFs scans a library of these files and returns a getter for its API.
func scanPDFs(t *testing.T, build func(dir string)) (*Server, string, func(string) *httptest.ResponseRecorder) {
	t.Helper()
	dir := t.TempDir()
	build(dir)
	srv := newTestServer(t)
	srv.ComicDirs, srv.CoverDir, srv.Password = []string{dir}, t.TempDir(), opdsTestPassword
	t.Cleanup(func() { store.SetLibraryRoots(nil) })
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
	h := srv.NewRouter()
	return srv, dir, func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.SetBasicAuth("x", opdsTestPassword)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
}

func issueNames(t *testing.T, srv *Server, series string) []string {
	t.Helper()
	issues, err := srv.Store.ListIssues(series)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range issues {
		out = append(out, i.Filename+"#"+i.Number)
	}
	return out
}

func TestPDFSeriesFromScanToPage(t *testing.T) {
	srv, _, get := scanPDFs(t, func(dir string) {
		os.Mkdir(filepath.Join(dir, "Planet"), 0o755)
		testpdf.Write(t, filepath.Join(dir, "Planet", "Planet 010 (1953).pdf"), testpdf.Page{W: 400, H: 600})
		testpdf.Write(t, filepath.Join(dir, "Planet", "Planet 002 (1953).PDF"),
			testpdf.Page{W: 400, H: 600, R: 1}, testpdf.Page{W: 800, H: 600, B: 1})
	})
	if got, want := issueNames(t, srv, "planet"), []string{"Planet 002 (1953).PDF#2", "Planet 010 (1953).pdf#10"}; !slices.Equal(got, want) {
		t.Fatalf("issues %q, want %q", got, want)
	}
	id := pathToID("Planet/Planet 002 (1953).PDF")

	page := func(path string) (string, image.Config) {
		w := get(path)
		cfg, _, err := image.DecodeConfig(w.Body)
		if w.Code != 200 || err != nil {
			t.Fatalf("%s: status %d, %v", path, w.Code, err)
		}
		return w.Header().Get("Content-Type"), cfg
	}
	ct, second := page("/comics/" + id + "/pages/1")
	if ct != "image/jpeg" || second.Width != 4096 {
		t.Errorf("page 1: %s %dx%d", ct, second.Width, second.Height)
	}
	if w := get("/comics/" + id + "/pages/2"); w.Code != 404 {
		t.Errorf("page past the end: %d", w.Code)
	}
	page("/comics/" + id + "/pages/1/thumbnail")
	page("/comics/" + id + "/cover")
	page("/library/planet/cover")
	if _, err := os.Stat(filepath.Join(srv.CoverDir, "series_planet.jpg")); err != nil {
		t.Error("the scan made no cover: ", err)
	}

	var man struct{ Pages []pageSize }
	json.Unmarshal(get("/comics/"+id+"/manifest").Body.Bytes(), &man)
	if want := []pageSize{{2048, 3072}, {4096, 3072}}; !slices.Equal(man.Pages, want) {
		t.Errorf("manifest %v, want %v", man.Pages, want)
	}
	var info struct {
		PageCount int `json:"page_count"`
	}
	json.Unmarshal(get("/comics/"+id+"/info").Body.Bytes(), &info)
	if info.PageCount != 2 {
		t.Errorf("page_count %d", info.PageCount)
	}

	feed := parseFeed(t, get("/opds/series/planet").Body.String())
	acq := feed.Entries[0].link("http://opds-spec.org/acquisition")
	pse := feed.Entries[0].link("http://vaemendis.net/opds-pse/stream")
	if acq == nil || acq.Type != "application/pdf" || pse == nil || pse.Count != "2" {
		t.Errorf("OPDS: download %+v, stream %+v", acq, pse)
	}
	w := get("/opds/download/" + id)
	if b, _ := io.ReadAll(w.Body); w.Code != 200 || !strings.HasPrefix(string(b), "%PDF-") {
		t.Errorf("download: %d", w.Code)
	}
}

func TestScanPrefersTheArchiveOverItsPDF(t *testing.T) {
	srv, _, _ := scanPDFs(t, func(dir string) {
		addComics(t, dir, "Both/Both 001.cbz")
		testpdf.Write(t, filepath.Join(dir, "Both", "both 001.PDF"), testpdf.Page{W: 100, H: 150})
		testpdf.Write(t, filepath.Join(dir, "Both", "Both 002.pdf"), testpdf.Page{W: 100, H: 150})
	})
	if got, want := issueNames(t, srv, "both"), []string{"Both 001.cbz#1", "Both 002.pdf#2"}; !slices.Equal(got, want) {
		t.Errorf("issues %q, want %q", got, want)
	}
}

// PDFs that can't be shown must not look like an unplugged drive, which
// aborts the scan after a few failures in a row.
func TestScanGoesOnPastBrokenPDFs(t *testing.T) {
	names := []string{"A", "B", "C", "D", "E", "F", "G"}
	if len(names) <= maxConsecutiveScanFailures {
		t.Fatal("too few to trip the limit")
	}
	srv, _, get := scanPDFs(t, func(dir string) {
		for _, n := range names {
			os.Mkdir(filepath.Join(dir, n), 0o755)
			os.WriteFile(filepath.Join(dir, n, n+" 001.pdf"), []byte("broken"), 0o644)
		}
		os.Mkdir(filepath.Join(dir, "Zed"), 0o755)
		testpdf.Write(t, filepath.Join(dir, "Zed", "Zed 001.pdf"), testpdf.Page{W: 100, H: 150})
	})
	if _, err := srv.Store.GetSeries("zed"); err != nil {
		t.Error("the scan stopped early: ", err)
	}
	if w := get("/comics/" + pathToID("A/A 001.pdf") + "/pages/0"); w.Code != 500 {
		t.Errorf("a broken PDF's page: %d", w.Code)
	}
}

func TestPDFExtensionsAgree(t *testing.T) {
	for ext := range comicExts {
		if _, err := archive.Open("/nowhere/x" + ext); err != nil && strings.Contains(err.Error(), "unsupported") {
			t.Errorf("the scanner lists %s but archive can't open it", ext)
		}
	}
}

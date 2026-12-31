package server

import (
	"encoding/json"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/internal/testpdf"
	"github.com/rthaines211/gutter-server/server/admin"
)

// addEPUB puts one of the archive package's test ePUBs at path.
func addEPUB(t *testing.T, path, fixture string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../archive/testdata/epub", fixture))
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEPUBSeriesFromScanToPage(t *testing.T) {
	srv, _, get := scanPDFs(t, func(dir string) {
		addEPUB(t, filepath.Join(dir, "Star Bakers", "Star Bakers.epub"), "store_manga.epub") // its number is in the book
		addEPUB(t, filepath.Join(dir, "Star Bakers", "Zed 010.EPUB"), "kcc.epub")
	})
	if got, want := issueNames(t, srv, "star-bakers"), []string{"Star Bakers.epub#3", "Zed 010.EPUB#10"}; !slices.Equal(got, want) {
		t.Fatalf("issues %q, want %q", got, want)
	}
	s, err := srv.Store.GetSeries("star-bakers")
	if err != nil || s.Writer == "" || s.Publisher != "Test Press" {
		t.Errorf("series %+v, %v", s, err)
	}
	if _, err := os.Stat(filepath.Join(srv.CoverDir, "series_star-bakers.jpg")); err != nil {
		t.Error("the scan made no cover: ", err)
	}

	id := pathToID("Star Bakers/Star Bakers.epub")
	w := get("/comics/" + id + "/pages/4")
	cfg, _, err := image.DecodeConfig(w.Body)
	if w.Code != 200 || err != nil || cfg.Width != 120 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("the wide page: %d, %v, %+v, %s", w.Code, err, cfg, w.Header().Get("Content-Type"))
	}
	if w := get("/comics/" + id + "/pages/7"); w.Code != 404 {
		t.Errorf("page past the end: %d", w.Code)
	}
	for _, p := range []string{"/cover", "/pages/1/thumbnail", "/bubbles"} {
		if w := get("/comics/" + id + p); w.Code != 200 {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	var man struct{ Pages []pageSize }
	json.Unmarshal(get("/comics/"+id+"/manifest").Body.Bytes(), &man)
	if len(man.Pages) != 7 || man.Pages[4] != (pageSize{120, 90}) {
		t.Errorf("manifest %v", man.Pages)
	}
	var info struct {
		PageCount int    `json:"page_count"`
		Direction string `json:"reading_direction"`
		Number    string
	}
	json.Unmarshal(get("/comics/"+id+"/info").Body.Bytes(), &info)
	if info.PageCount != 7 || info.Direction != "rtl" || info.Number != "3" {
		t.Errorf("info %+v", info)
	}

	feed := parseFeed(t, get("/opds/series/star-bakers").Body.String())
	for _, e := range feed.Entries {
		acq := e.link("http://opds-spec.org/acquisition")
		pse := e.link("http://vaemendis.net/opds-pse/stream")
		if acq == nil || acq.Type != "application/epub+zip" || pse == nil || pse.Count == "0" {
			t.Errorf("OPDS: download %+v, stream %+v", acq, pse)
		}
	}
	w = get("/opds/download/" + id)
	if b, _ := io.ReadAll(w.Body); w.Code != 200 || !strings.HasPrefix(string(b), "PK") || w.Header().Get("Content-Type") != "application/epub+zip" {
		t.Errorf("download: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
}

// A manga whose ComicInfo.xml says that it is read from right to left tells
// SpinRack so, and one that only says it is a manga doesn't.
func TestInfoHasTheDirectionInTheDetails(t *testing.T) {
	_, _, get := scanPDFs(t, func(dir string) {
		for name, manga := range map[string]string{"1": "YesAndRightToLeft", "2": " yesandrighttoleft ", "3": "Yes", "4": "No"} {
			writeZipOf(t, filepath.Join(dir, "M", "M "+name+".cbz"), "1.jpg", []byte("x"),
				"ComicInfo.xml", []byte("<ComicInfo><Manga>"+manga+"</Manga></ComicInfo>"))
		}
	})
	for name, want := range map[string]bool{"1": true, "2": true, "3": false, "4": false} {
		b := get("/comics/" + pathToID("M/M "+name+".cbz") + "/info").Body.String()
		if got := strings.Contains(b, `"reading_direction":"rtl"`); got != want {
			t.Errorf("M %s: %s", name, b)
		}
	}
}

// Any other comic says nothing of its direction.
func TestInfoHasNoDirectionForOthers(t *testing.T) {
	_, _, get := scanPDFs(t, func(dir string) {
		addComics(t, dir, "A/A 001.cbz")
		addEPUB(t, filepath.Join(dir, "A", "A 002.epub"), "calibre.epub")
	})
	for _, n := range []string{"A/A 001.cbz", "A/A 002.epub"} {
		if b := get("/comics/" + pathToID(n) + "/info").Body.String(); strings.Contains(b, "reading_direction") {
			t.Errorf("%s: %s", n, b)
		}
	}
}

// Novels and locked books stay out of the library, and a folder of only those
// is no series. Locked ones are named in the scan status, novels aren't.
func TestScanLeavesOutEPUBsThatAreNoComics(t *testing.T) {
	srv, dir, get := scanPDFs(t, func(dir string) {
		addEPUB(t, filepath.Join(dir, "Mixed", "Mixed 001.epub"), "calibre.epub")
		addEPUB(t, filepath.Join(dir, "Mixed", "Mixed 002.epub"), "locked.epub")
		addEPUB(t, filepath.Join(dir, "Mixed", "Mixed 003.epub"), "novel.epub")
		addEPUB(t, filepath.Join(dir, "Novels", "Night.epub"), "novel.epub")
	})
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	// It says it's book 2, which goes before its name.
	if got := issueNames(t, srv, "mixed"); !slices.Equal(got, []string{"Mixed 001.epub#2"}) {
		t.Errorf("issues %q", got)
	}
	if s, _ := srv.Store.GetSeries("novels"); s != nil {
		t.Error("a folder of novels became a series")
	}
	locked := func() []string {
		var st struct {
			Locked []string `json:"locked_epubs"`
		}
		json.Unmarshal(get("/library/refresh/status").Body.Bytes(), &st)
		return st.Locked
	}
	if got := locked(); !slices.Equal(got, []string{"Mixed 002.epub"}) {
		t.Errorf("locked %q", got)
	}
	if s := scanStatus(t, srv); len(s.UnreadableComics) != 1 || s.UnreadableComics[0].Path != filepath.Join(dir, "Mixed", "Mixed 002.epub") ||
		s.UnreadableComics[0].Code != archive.Locked || !strings.Contains(s.UnreadableComics[0].Text, "store") {
		t.Errorf("unreadable %+v", s.UnreadableComics)
	}

	// Replaced with one that opens: the next scan lists it, as the number 2 that
	// the other then can't be.
	addEPUB(t, filepath.Join(dir, "Mixed", "Mixed 002.epub"), "kcc.epub")
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
	if got := issueNames(t, srv, "mixed"); !slices.Equal(got, []string{"Mixed 001.epub#1", "Mixed 002.epub#2"}) {
		t.Errorf("issues %q", got)
	}
	if got := locked(); len(got) != 0 {
		t.Errorf("locked %q", got)
	}
}

func TestScanPrefersArchiveThenEPUBThenPDF(t *testing.T) {
	srv, _, _ := scanPDFs(t, func(dir string) {
		addComics(t, dir, "Both/Both 001.cbz")
		for _, n := range []string{"001", "002", "003"} {
			testpdf.Write(t, filepath.Join(dir, "Both", "Both "+n+".pdf"), testpdf.Page{W: 100, H: 150})
		}
		addEPUB(t, filepath.Join(dir, "Both", "both 001.epub"), "kcc.epub")
		addEPUB(t, filepath.Join(dir, "Both", "Both 002.epub"), "kcc.epub")
		addEPUB(t, filepath.Join(dir, "Both", "Both 003.epub"), "locked.epub") // the PDF still opens
	})
	if got, want := issueNames(t, srv, "both"), []string{"Both 001.cbz#1", "Both 002.epub#2", "Both 003.pdf#3"}; !slices.Equal(got, want) {
		t.Errorf("issues %q, want %q", got, want)
	}
}

// A half-copied ePUB is listed like a half-copied CBZ, and not remembered as
// one to leave out.
func TestHalfAnEPUBIsNotLeftOut(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "X 001.epub")
	addEPUB(t, p, "kcc.epub")
	fi, _ := os.Stat(p)
	os.Truncate(p, fi.Size()/2)
	if got, _ := listComics(dir); !slices.Equal(got, []string{"X 001.epub"}) {
		t.Errorf("%q", got)
	}
	if _, known := epubSkips.Load(p); known {
		t.Error("remembered")
	}
}

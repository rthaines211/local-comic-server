package archive

import (
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"

	"github.com/rthaines211/gutter-server/internal/testpdf"
)

func usePageCache(t *testing.T) string {
	t.Helper()
	old := cbrCacheDir
	dir := t.TempDir()
	PreparePDF() // so the compile cache isn't in a folder that goes away
	SetCBRCacheDir(dir)
	t.Cleanup(func() { SetCBRCacheDir(old) })
	return dir
}

func pageImage(t *testing.T, r Reader, i int) image.Image {
	t.Helper()
	rc, ct, err := r.PageAt(i)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if ct != "image/jpeg" {
		t.Fatalf("content type %q", ct)
	}
	img, err := jpeg.Decode(rc)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func isRed(img image.Image) bool {
	r, g, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
	return r > 0xE000 && g < 0x2000 && b < 0x2000
}

func TestPDFPages(t *testing.T) {
	usePageCache(t)
	path := filepath.Join(t.TempDir(), "x.PDF")
	testpdf.Write(t, path,
		testpdf.Page{W: 400, H: 600, R: 1},
		testpdf.Page{W: 800, H: 600, B: 1}) // a spread
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if r.PageCount() != 2 || len(r.PageNames()) != 2 || r.ComicInfoXML() != nil {
		t.Fatalf("count %d names %v", r.PageCount(), r.PageNames())
	}
	first, second := pageImage(t, r, 0), pageImage(t, r, 1)
	if !isRed(first) || isRed(second) {
		t.Error("pages came out in the wrong color or order")
	}
	for i, img := range []image.Image{first, second} {
		w, h := r.(*PDFReader).PageSize(i)
		if b := img.Bounds(); b.Dx() != w || b.Dy() != h {
			t.Errorf("page %d is %v, PageSize says %dx%d", i, b, w, h)
		}
	}
	if b := first.Bounds(); b.Dx() != 2048 || b.Dy() != 3072 {
		t.Errorf("portrait page is %v", b)
	}
	if b := second.Bounds(); b.Dx() != 4096 || b.Dy() != 3072 {
		t.Errorf("spread is %v", b)
	}
	if _, _, err := r.PageAt(2); err == nil {
		t.Error("page past the end opened")
	}
	if _, _, err := r.PageAt(-1); err == nil {
		t.Error("page -1 opened")
	}
}

func TestPDFPixelsStaysInBounds(t *testing.T) {
	for _, s := range [][2]float64{{612, 792}, {1, 14400}, {14400, 1}, {14400, 14400}, {1e-9, 1e9}, {3000, 200}} {
		p := pdfPixels(s[0], s[1])
		if p[0] < 1 || p[1] < 1 || p[0] > pdfMaxSide || p[1] > pdfMaxSide || p[0]*p[1] > pdfMaxPixels*101/100 {
			t.Errorf("%v -> %v", s, p)
		}
	}
	if p := pdfPixels(0, 100); p != [2]int{} {
		t.Errorf("no width -> %v", p)
	}
}

func TestPDFPageCache(t *testing.T) {
	cacheDir := usePageCache(t)
	path := filepath.Join(t.TempDir(), "x.pdf")
	testpdf.Write(t, path, testpdf.Page{W: 100, H: 150, R: 1})
	r, err := OpenPDF(path)
	if err != nil {
		t.Fatal(err)
	}
	pageImage(t, r, 0)
	cached := filepath.Join(r.dir, pdfPageName(0))
	if _, err := os.Stat(cached); err != nil {
		t.Fatal(err)
	}
	// Served from the cache: the drawn file is what comes back.
	if err := os.WriteFile(cached, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	rc, _, err := r.PageAt(0)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(rc); string(b) != "kept" {
		t.Error("page was drawn again")
	}
	rc.Close()

	// A replaced file gets its own pages.
	testpdf.Write(t, path, testpdf.Page{W: 100, H: 150, B: 1}, testpdf.Page{W: 100, H: 150})
	r2, err := OpenPDF(path)
	if err != nil {
		t.Fatal(err)
	}
	if r2.dir == r.dir || isRed(pageImage(t, r2, 0)) {
		t.Error("the old file's page was served")
	}

	// The CBR limit and evictor cover these folders too.
	oldMax := cbrCacheMaxBytes.Load()
	defer func() { cbrCacheMaxBytes.Store(oldMax) }()
	cbrCacheMaxBytes.Store(1)
	EvictCBRCache()
	if left, _ := filepath.Glob(filepath.Join(cacheDir, "pdf_*")); len(left) != 0 {
		t.Errorf("not evicted: %v", left)
	}
	pageImage(t, r2, 0) // and an open reader draws again
}

func TestPDFThatCantBeShown(t *testing.T) {
	dir := t.TempDir()
	junk := filepath.Join(dir, "junk.pdf")
	os.WriteFile(junk, []byte("not a pdf"), 0o644)
	empty := filepath.Join(dir, "empty.pdf")
	os.WriteFile(empty, nil, 0o644)
	big := filepath.Join(dir, "big.pdf")
	if f, err := os.Create(big); err != nil {
		t.Fatal(err)
	} else {
		if err := f.Truncate(MaxPDFBytes + 1); err != nil {
			t.Skip(err)
		}
		f.Close()
	}
	for _, p := range []string{junk, empty, big, "testdata/locked.pdf"} {
		if _, err := Open(p); !errors.Is(err, ErrPDF) {
			t.Errorf("%s: %v, want ErrPDF", p, err)
		}
	}
	if _, err := Open(filepath.Join(dir, "gone.pdf")); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrPDF) {
		t.Errorf("missing file: %v", err)
	}
	// Only printing or copying is restricted: any reader opens it.
	if _, err := Open("testdata/owner-only.pdf"); err != nil {
		t.Errorf("owner password: %v", err)
	}
}

// A page that would take forever is stopped, and the next PDF still opens.
func TestPDFTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bomb.pdf")
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 900] /Contents 4 0 R /Resources << /XObject << /X 5 0 R >> >> >>",
		testpdf.Stream("", "/X Do")}
	const levels = 6 // about a minute's work: it goes on after we give up on it
	for i := range levels {
		body, res := "", ""
		if i < levels-1 {
			for range 20 {
				body += "/X Do\n"
			}
			res = fmt.Sprintf("/XObject << /X %d 0 R >>", 6+i)
		} else {
			body = "1 0 0 rg 0 0 600 900 re f"
		}
		objs = append(objs, testpdf.Stream("/Type /XObject /Subtype /Form /BBox [0 0 600 900] /Resources << "+res+" >>", body))
	}
	testpdf.WriteObjects(t, path, objs...)
	start := time.Now()
	for range pdfMaxRenders + 1 { // each must give its place back
		err := withPDF(path, time.Second, func(p pdfium.Pdfium, doc references.FPDF_DOCUMENT) error {
			_, err := p.RenderPageInPixels(&requests.RenderPageInPixels{
				Page:  requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: 0}},
				Width: 600, Height: 900})
			return err
		})
		if !errors.Is(err, ErrPDF) {
			t.Fatalf("got %v, want ErrPDF", err)
		}
	}
	if d := time.Since(start); d > 3*time.Second { // only the first try waits
		t.Errorf("took %s", d)
	}
	good := filepath.Join(t.TempDir(), "good.pdf")
	testpdf.Write(t, good, testpdf.Page{W: 100, H: 150, R: 1})
	r, err := Open(good)
	if err != nil {
		t.Fatal(err)
	}
	if !isRed(pageImage(t, r, 0)) {
		t.Error("wrong page after a timeout")
	}
}

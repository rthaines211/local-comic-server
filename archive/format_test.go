package archive

import (
	"bytes"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/solid.cb7 is `7z a`, copy.cb7 `7z a -ms=off -mx=0`; ustar.cbt and
// v7.cbt are `tar --format=…`. Each holds the same folder B.

func copyAs(t *testing.T, fixture, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + fixture)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), name)
	write(t, dst, b)
	return dst
}

func TestOpenCB7AndCBT(t *testing.T) {
	for _, cache := range []string{"", t.TempDir()} {
		useCBRCache(t, cache)
		for fixture, name := range map[string]string{
			"solid.cb7": "a.cb7", "copy.cb7": "a.CB7", "ustar.cbt": "a.cbt", "v7.cbt": "b.cbt",
		} {
			path := copyAs(t, fixture, name)
			r, err := Open(path)
			if err != nil {
				t.Fatalf("%s: %v", fixture, err)
			}
			if r.PageCount() != 3 {
				t.Fatalf("%s: %d pages", fixture, r.PageCount())
			}
			for i, size := range []int{5474, 5433, 6657} { // 1, 2, 10
				rc, ct, err := r.PageAt(i)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(rc)
				rc.Close()
				if _, _, err := image.Decode(bytes.NewReader(b)); err != nil || len(b) != size || ct != "image/jpeg" {
					t.Errorf("%s page %d: %d bytes, %s, %v", fixture, i, len(b), ct, err)
				}
			}
			r.Close()
			if info, err := ReadComicInfo(path); err != nil || !strings.Contains(string(info), "<Number>7</Number>") {
				t.Errorf("%s: ComicInfo %q, %v", fixture, info, err)
			}
		}
	}
}

// Every kind opens under every name that isn't its own.
func TestOpenWrongEnding(t *testing.T) {
	useCBRCache(t, t.TempDir())
	cbz := filepath.Join(t.TempDir(), "z.cbz")
	writeZip(t, cbz, "1.jpg", "2.jpg", "3.jpg", "4.jpg")
	zipped, _ := os.ReadFile(cbz)
	rar4 := rar4([2]string{"1.jpg", "one"}, [2]string{"2.jpg", "two"})
	for _, ext := range []string{".cbz", ".cbr", ".cb7", ".cbt", ".CBZ", ".pdf"} {
		for fixture, pages := range map[string]int{"rar5.cbr": 4, "solid.cb7": 3, "ustar.cbt": 3} {
			r, err := Open(copyAs(t, fixture, "a"+ext))
			if err != nil {
				t.Errorf("%s as %s: %v", fixture, ext, err)
			} else if r.PageCount() != pages {
				t.Errorf("%s as %s: %d pages", fixture, ext, r.PageCount())
			}
		}
		for what, c := range map[string]struct {
			data  []byte
			pages int
		}{"zip": {zipped, 4}, "rar4": {rar4, 2}} {
			p := filepath.Join(t.TempDir(), "a"+ext)
			write(t, p, c.data)
			r, err := Open(p)
			if err != nil {
				t.Errorf("%s as %s: %v", what, ext, err)
				continue
			}
			if r.PageCount() != c.pages {
				t.Errorf("%s as %s: %d pages", what, ext, r.PageCount())
			}
			r.Close()
		}
	}
	if _, err := Open(copyAs(t, "ustar.cbt", "a.txt")); err == nil {
		t.Error("opened a .txt")
	}
}

func TestDamagedCB7AndCBT(t *testing.T) {
	useCBRCache(t, t.TempDir())
	for _, fixture := range []string{"solid.cb7", "copy.cb7", "ustar.cbt"} {
		b, _ := os.ReadFile("testdata/" + fixture)
		n := len(b) / 3
		if fixture == "ustar.cbt" {
			n = 1800 // in the first page: later, the pages before it open
		}
		cut := filepath.Join(t.TempDir(), "cut"+filepath.Ext(fixture))
		write(t, cut, b[:n])
		if r, err := Open(cut); err == nil {
			t.Errorf("%s cut short: %d pages, no error", fixture, r.PageCount())
		}
		wantKept(t, cut, b[:n])

		if fixture == "ustar.cbt" {
			continue // a tar has no checksums for its files
		}
		bad := bytes.Clone(b)
		bad[len(b)/3] ^= 0xff
		p := filepath.Join(t.TempDir(), "bad.cb7")
		write(t, p, bad)
		wantKept(t, p, bad)
	}
}

func TestCB7TooLarge(t *testing.T) {
	useCBRCache(t, t.TempDir())
	old := max7zBytes
	max7zBytes = 10000
	defer func() { max7zBytes = old }()
	if _, err := Open("testdata/solid.cb7"); err == nil {
		t.Error("opened")
	}
}

func TestConvertCB7AndCBT(t *testing.T) {
	useCBRCache(t, t.TempDir())
	for _, fixture := range []string{"solid.cb7", "copy.cb7", "ustar.cbt"} {
		src := copyAs(t, fixture, "Saga 001"+filepath.Ext(fixture))
		got, err := ConvertToCbz(src)
		if err != nil {
			t.Fatalf("%s: %v", fixture, err)
		}
		e := zipEntries(t, got)
		if len(e) != 4 || len(e["B/10.jpg"]) != 6657 || e["ComicInfo.xml"] == "" {
			t.Errorf("%s: %d entries", fixture, len(e))
		}
		if _, err := os.Stat(src); err == nil || filepath.Base(got) != "Saga 001.cbz" {
			t.Errorf("%s: %s, and the original is there: %v", fixture, got, err == nil)
		}
	}
}

// A RAR called .cbz becomes a zip under the name it has.
func TestConvertWrongEndingInPlace(t *testing.T) {
	useCBRCache(t, t.TempDir())
	for _, name := range []string{"Saga 001.cbz", "Saga 001.CBZ"} {
		src := copyAs(t, "rar5.cbr", name)
		if IsCBZ(src) {
			t.Fatal("a RAR is a CBZ")
		}
		got, err := ConvertToCbz(src)
		if err != nil || got != src || !IsCBZ(got) {
			t.Fatalf("%s, %v", got, err)
		}
		r, err := Open(got)
		if err != nil {
			t.Fatal(err)
		}
		if h := pageHashes(t, r); strings.Join(h, " ") != strings.Join(rar5Pages, " ") {
			t.Errorf("pages = %v", h)
		}
		r.Close()
		if all, _ := os.ReadDir(filepath.Dir(src)); len(all) != 1 {
			t.Errorf("left behind: %v", all)
		}
		if _, err := ConvertToCbz(got); err == nil {
			t.Error("converted a CBZ")
		}
	}
	b, _ := os.ReadFile("testdata/rar5.cbr")
	cut := filepath.Join(t.TempDir(), "cut.cbz")
	write(t, cut, b[:len(b)/2])
	wantKept(t, cut, b[:len(b)/2])
	wantKept(t, copyAs(t, "locked.pdf", "a.cbz"), must(os.ReadFile("testdata/locked.pdf")))
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func TestAVIFPages(t *testing.T) {
	useCBRCache(t, t.TempDir())
	page := must(os.ReadFile("testdata/page.avif"))
	src := filepath.Join(t.TempDir(), "a.cbr")
	write(t, src, rar4([2]string{"1.AVIF", string(page)}, [2]string{"2.jpg", "two"}))
	for range 2 { // as a CBR, then as the CBZ made of it
		r, err := Open(src)
		if err != nil || r.PageCount() != 2 {
			t.Fatal(r, err)
		}
		rc, ct, err := r.PageAt(0)
		if err != nil || ct != "image/avif" {
			t.Fatal(ct, err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		r.Close()
		if !bytes.Equal(b, page) {
			t.Error("the page isn't the file's own")
		}
		if strings.HasSuffix(src, ".cbr") {
			if src, err = ConvertToCbz(src); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func near(c color.Color, r, g, b uint32) bool {
	cr, cg, cb, _ := c.RGBA()
	d := func(a, b uint32) bool { return max(a, b)-min(a, b) < 12 }
	return d(cr>>8, r) && d(cg>>8, g) && d(cb>>8, b)
}

func TestDecodeAVIF(t *testing.T) {
	for _, c := range []struct {
		file    string
		w, h    int
		x, y    int
		r, g, b uint32
	}{
		{"page.avif", 400, 600, 200, 200, 250, 60, 10},
		{"page10bit.avif", 64, 96, 30, 30, 200, 30, 40},
	} {
		data := must(os.ReadFile("testdata/" + c.file))
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || format != "avif" || cfg.Width != c.w || cfg.Height != c.h {
			t.Errorf("%s: %v %s %v", c.file, cfg, format, err)
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if img.Bounds().Dx() != c.w || !near(img.At(c.x, c.y), c.r, c.g, c.b) {
			t.Errorf("%s: %v, %v", c.file, img.Bounds(), img.At(c.x, c.y))
		}
	}
}

// A damaged picture is an error, never a black cover, and leaves the next alone.
func TestDecodeDamagedAVIF(t *testing.T) {
	data := must(os.ReadFile("testdata/page.avif"))
	for _, n := range []int{12, 100, len(data) / 2, len(data) - 40} {
		if _, _, err := image.Decode(bytes.NewReader(data[:n])); err == nil {
			t.Errorf("cut at %d: no error", n)
		}
	}
	for i := 12; i < len(data); i += 7 {
		bad := bytes.Clone(data)
		bad[i] ^= 0xff
		image.Decode(bytes.NewReader(bad)) // must not panic
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		t.Error(err)
	}
}

package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/rthaines211/gutter-server/internal/testpdf"
)

func noise(w, h int) image.Image {
	r := rand.New(rand.NewSource(2))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(r.Intn(256)), 255})
		}
	}
	return img
}

func noisyJPEG(t *testing.T) []byte {
	return encoded(t, func(b io.Writer) error { return jpeg.Encode(b, noise(200, 300), nil) })
}

func TestWholePicture(t *testing.T) {
	j := noisyJPEG(t)
	p := encoded(t, func(b io.Writer) error { return png.Encode(b, noise(100, 100)) })
	g := encoded(t, func(b io.Writer) error { return gif.Encode(b, noise(100, 100), nil) })
	webp := append([]byte("RIFF\x18\x00\x00\x00WEBPVP8 \x0c\x00\x00\x00"), make([]byte, 12)...)
	avif := must(os.ReadFile("testdata/page.avif"))
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	heic, jxl := must(os.ReadFile("testdata/page.heic")), must(os.ReadFile("testdata/page.jxl"))
	flipped := slices.Clone(p)
	flipped[len(p)/2] ^= 0xff
	holed := slices.Clone(j)
	copy(holed[len(j)/2:], make([]byte, 5000))
	for _, c := range []struct {
		name string
		b    []byte
		want bool
	}{
		{"jpeg", j, true},
		{"jpeg without its end mark", j[:len(j)-2], true},
		{"jpeg with zeros after it", join(j, make([]byte, 9000)), true},
		{"jpeg with a note after it", join(j, make([]byte, 9000), []byte("made by a scanner")), true},
		{"half a jpeg", j[:len(j)/2], false},
		{"half a jpeg, then zeros", join(j[:len(j)/2], make([]byte, 9000)), false},
		{"jpeg with a hole", holed, false},
		{"png", p, true},
		{"half a png", p[:len(p)/2], false},
		{"png with a wrong byte", flipped, false},
		{"gif", g, true},
		{"half a gif", g[:len(g)/2], false},
		{"webp", webp, true},
		{"half a webp", webp[:20], false},
		{"avif", avif, true},
		{"heic", heic, true},
		{"jxl", jxl, true},
		{"half an avif", avif[:len(avif)/2], false},
		{"nothing", nil, false},
		{"zeros", make([]byte, 5000), false},
		{"a web page", []byte("<html><body>404 not found"), false},
		{"a kind it doesn't know", []byte("\x01\x02\x03\x04 something else"), true},
	} {
		if got := wholePicture(c.b); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestCheckPages(t *testing.T) {
	dir := t.TempDir()
	good := noisyJPEG(t)
	page := func(n string, b []byte) [2]string { return [2]string{n, string(b)} }
	// Out of order, so that the numbers are of the pages as they are shown.
	pages := [][2]string{page("10.jpg", good), page("1.jpg", good), page("2.jpg", good), page("3.jpg", good), page("ComicInfo.xml", []byte("<ComicInfo/>"))}
	spoil := func(b []byte, nth int) []byte { // a byte in the nth page, as a bad disk would
		b = slices.Clone(b)
		at := 0
		for range nth + 1 {
			at += bytes.Index(b[at:], good[:100]) + 1
		}
		b[at+len(good)/2] ^= 0xff
		return b
	}
	zipped, rared, tarred := zipOf(t, 0, zip.Store, pages...), rar4(pages...), tarOf(pages...)
	two := zipOf(t, 0, zip.Store, page("B.cbz", zipOf(t, 0, zip.Store, pages[:2]...)), page("A.cbr", spoil(rar4(pages[2:4]...), 0)))
	inB := slices.Clone(two)
	inB[bytes.Index(two, good[:100])+500] ^= 0xff
	short := slices.Clone(pages)
	short[2][1] = short[2][1][:len(good)/2] // was already so when it was packed
	for _, c := range []struct {
		name string
		b    []byte
		want PageCheck
		err  string // problem
	}{
		{"good.cbz", zipped, PageCheck{Pages: 4}, ""},
		{"good.cbr", rared, PageCheck{Pages: 4}, ""},
		{"good.cbt", tarred, PageCheck{Pages: 4}, ""},
		{"zip.cbr", zipped, PageCheck{Pages: 4}, ""},
		{"bad.cbz", spoil(zipped, 0), PageCheck{Pages: 4, Damaged: []int{3}}, ""},
		{"bad.cbr", spoil(rared, 2), PageCheck{Pages: 4, Damaged: []int{1}}, ""},
		{"short.cbz", zipOf(t, 0, zip.Store, short...), PageCheck{Pages: 4, Damaged: []int{1}}, ""},
		{"short.cbt", tarOf(short...), PageCheck{Pages: 4, Damaged: []int{1}}, ""},
		{"cut.cbz", zipped[:len(zipped)*5/8], PageCheck{Pages: 2, Cut: true}, ""},
		{"cut.cbr", rared[:len(rared)*5/8], PageCheck{Pages: 2, Cut: true}, ""},
		{"pack.cbz", two, PageCheck{Pages: 4, Damaged: []int{0}}, ""},
		{"badpack.cbz", inB, PageCheck{Pages: 2, Damaged: []int{0}, Cut: true}, ""},
		{"unnamed.cbz", zipOf(t, 0, zip.Store, page("a", good), page("b", good)), PageCheck{Pages: 2}, ""},
		{"unnamed.cbt", tarOf(page("a", good), page("b", good)), PageCheck{Pages: 2}, ""},
		{"locked.cbz", zipOf(t, 1, zip.Store, pages...), PageCheck{}, Locked},
		{"none.cbz", zipOf(t, 0, zip.Store, pages[4]), PageCheck{}, Empty},
		{"empty.cbz", nil, PageCheck{}, Empty},
		{"all.cbz", spoil(zipOf(t, 0, zip.Store, pages[0]), 0), PageCheck{}, Damaged},
		{"noise.cbz", []byte("not a zip at all"), PageCheck{}, Damaged},
	} {
		path := filepath.Join(dir, c.name)
		write(t, path, c.b)
		got, err := CheckPages(context.Background(), path)
		if p := Problem(path, err); p != c.err || got.Pages != c.want.Pages || got.Cut != c.want.Cut || !slices.Equal(got.Damaged, c.want.Damaged) {
			t.Errorf("%s: %+v, %q (%v), want %+v, %q", c.name, got, p, err, c.want, c.err)
		}
		if now := must(os.ReadFile(path)); !bytes.Equal(now, c.b) {
			t.Errorf("%s was changed", c.name)
		}
	}
	// It needs no folder for unpacked pages.
	cache := t.TempDir()
	useCBRCache(t, cache)
	for _, f := range []string{"testdata/rar5-solid.cbr", "testdata/solid.cb7", "testdata/ustar.cbt"} {
		if c, err := CheckPages(context.Background(), f); err != nil || c.Pages == 0 {
			t.Errorf("%s: %+v, %v", f, c, err)
		}
	}
	if left, _ := os.ReadDir(cache); len(left) > 0 {
		t.Errorf("kept %v", left)
	}
}

func TestCheckPagesOfPDF(t *testing.T) {
	dir := usePageCache(t)
	path := filepath.Join(t.TempDir(), "a.pdf")
	testpdf.Write(t, path, testpdf.Page{W: 100, H: 150, R: 1}, testpdf.Page{W: 100, H: 150, R: 1})
	if c, err := CheckPages(context.Background(), path); err != nil || c.Pages != 2 || c.Cut || len(c.Damaged) > 0 {
		t.Errorf("%+v, %v", c, err)
	}
	if kept, _ := filepath.Glob(filepath.Join(dir, "pdf_*")); len(kept) > 0 {
		t.Errorf("kept %v", kept)
	}
	if _, err := CheckPages(context.Background(), "testdata/locked.pdf"); Problem("testdata/locked.pdf", err) != Locked {
		t.Error(err)
	}
}

func TestCheckPagesStops(t *testing.T) {
	good := string(noisyJPEG(t))
	var pages [][2]string
	for i := range 20 {
		pages = append(pages, [2]string{strconv.Itoa(i) + ".jpg", good})
	}
	for name, b := range map[string][]byte{"a.cbz": zipOf(t, 0, zip.Store, pages...), "a.cbr": rar4(pages...), "a.cbt": tarOf(pages...)} {
		path := filepath.Join(t.TempDir(), name)
		write(t, path, b)
		ctx := &stopAfter{Context: context.Background(), left: 5}
		if c, err := CheckPages(ctx, path); !errors.Is(err, context.Canceled) || c.Pages != 0 {
			t.Errorf("%s: %+v, %v", name, c, err)
		}
		if ctx.asked > 9 {
			t.Errorf("%s: went on, asked %d times", name, ctx.asked)
		}
	}
}

// stopAfter is done after it was asked a few times.
type stopAfter struct {
	context.Context
	left, asked int
}

func (s *stopAfter) Err() error {
	if s.asked++; s.asked > s.left {
		return context.Canceled
	}
	return nil
}

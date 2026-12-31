package archive

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

type zipEntry struct {
	name string
	data []byte
}

func zipWith(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, e := range entries {
		w := must(zw.Create(e.name))
		must(w.Write(e.data))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// twoTone is red above and blue below, like testdata/page.jxl and page.heic.
func twoTone() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 64, 96))
	for y := range 96 {
		for x := range 64 {
			c := color.RGBA{200, 30, 30, 255}
			if y >= 48 {
				c = color.RGBA{30, 30, 200, 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func encoded(t *testing.T, encode func(io.Writer) error) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := encode(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegPage(t *testing.T) []byte {
	return encoded(t, func(w io.Writer) error { return jpeg.Encode(w, twoTone(), nil) })
}

func wantTwoTone(t *testing.T, r Reader, i int) {
	t.Helper()
	rc, ct, err := r.PageAt(i)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	img, err := jpeg.Decode(rc)
	if err != nil || ct != "image/jpeg" {
		t.Fatalf("page %d: %s, %v", i, ct, err)
	}
	if img.Bounds().Dx() != 64 || img.Bounds().Dy() != 96 || !near(img.At(30, 20), 200, 30, 30) || !near(img.At(30, 80), 30, 30, 200) {
		t.Errorf("page %d: %v, %v, %v", i, img.Bounds(), img.At(30, 20), img.At(30, 80))
	}
}

// Kinds that readers may not know go out as JPEG, however the comic is packed.
func TestPagesBecomeJPEG(t *testing.T) {
	useCBRCache(t, t.TempDir())
	pages := []zipEntry{
		{"1.jxl", must(os.ReadFile("testdata/page.jxl"))},
		{"2.bmp", encoded(t, func(w io.Writer) error { return bmp.Encode(w, twoTone()) })},
		{"3.tif", encoded(t, func(w io.Writer) error { return tiff.Encode(w, twoTone(), nil) })},
		{"4.TIFF", encoded(t, func(w io.Writer) error { return tiff.Encode(w, twoTone(), &tiff.Options{Compression: tiff.Deflate}) })},
		{"5.jfif", jpegPage(t)},
		{"6.jpe", jpegPage(t)},
	}
	dir := t.TempDir()
	cbz, cbr := filepath.Join(dir, "a.cbz"), filepath.Join(dir, "b.cbr")
	write(t, cbz, zipWith(t, pages...))
	write(t, cbr, zipWith(t, pages...))
	for _, path := range []string{cbz, cbr} {
		for _, open := range []func(string) (Reader, error){Open, func(p string) (Reader, error) { return OpenFront(p, 6) },
			func(p string) (Reader, error) { return openCBR(p) }} {
			r, err := open(path)
			if err != nil {
				t.Fatal(err)
			}
			if r.PageCount() != 6 {
				t.Fatalf("%s: %d pages", path, r.PageCount())
			}
			for i := range 6 {
				wantTwoTone(t, r, i)
			}
			r.Close()
		}
	}
	// What a page measures is known without turning it into a JPEG.
	for _, p := range pages {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(p.data)); err != nil || cfg.Width != 64 || cfg.Height != 96 {
			t.Errorf("%s: %v %v", p.name, cfg, err)
		}
	}
}

func TestHEIC(t *testing.T) {
	data := must(os.ReadFile("testdata/page.heic"))
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != 64 || cfg.Height != 96 {
		t.Errorf("%v %v", cfg, err)
	}
	path := filepath.Join(t.TempDir(), "a.cbz")
	write(t, path, zipWith(t, zipEntry{"1.heic", data}))
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if runtime.GOOS == "darwin" { // for real, with macOS's own
		wantTwoTone(t, r, 0)
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			t.Error(err)
		}
		return
	}
	rc, ct, err := r.PageAt(0) // as it is: an iPad knows it
	if err != nil || ct != "image/heic" || !bytes.Equal(must(io.ReadAll(rc)), data) {
		t.Error(ct, err)
	}
	was := appleJPEG
	defer func() { appleJPEG = was }()
	appleJPEG = func([]byte) ([]byte, error) { return jpegPage(t), nil }
	wantTwoTone(t, r, 0)
}

func TestDamagedJXL(t *testing.T) {
	data := must(os.ReadFile("testdata/page.jxl"))
	for _, n := range []int{2, 12, 40, len(data) / 2} {
		if _, err := DecodePicture(data[:n]); err == nil {
			t.Errorf("cut at %d: no error", n)
		}
	}
	for i := 2; i < len(data); i += 3 {
		bad := bytes.Clone(data)
		bad[i] ^= 0xff
		DecodePicture(bad) // must not panic
	}
	if _, err := DecodePicture(data); err != nil {
		t.Error(err)
	}
}

// See-through parts are paper, not black.
func TestSeeThroughIsWhite(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	jpg, err := toJPEG(encoded(t, func(w io.Writer) error { return tiff.Encode(w, img, nil) }), typeTIFF)
	if err != nil {
		t.Fatal(err)
	}
	if c := must(jpeg.Decode(bytes.NewReader(jpg))).At(5, 5); !near(c, 255, 255, 255) {
		t.Error(c)
	}
}

func TestPagesFoundByTheirContents(t *testing.T) {
	useCBRCache(t, t.TempDir())
	page := jpegPage(t)
	files := zipWith(t, zipEntry{"scan/10", page}, zipEntry{"scan/2", page}, zipEntry{"scan/3.dat", page},
		zipEntry{"scan/readme.txt", []byte("by me")}, zipEntry{"scan/empty", nil}, zipEntry{"__MACOSX/scan/._2", page})
	for _, name := range []string{"a.cbz", "a.cbr"} {
		path := filepath.Join(t.TempDir(), name)
		write(t, path, files)
		if _, err := Inspect(path); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		for _, open := range []func(string) (Reader, error){Open, func(p string) (Reader, error) { return OpenFront(p, 6) },
			func(p string) (Reader, error) { return openCBR(p) }} {
			r, err := open(path)
			if err != nil {
				t.Fatal(err)
			}
			if r.PageCount() != 3 {
				t.Fatalf("%s: pages %q", name, r.PageNames())
			}
			for i := range 3 {
				wantTwoTone(t, r, i)
			}
			r.Close()
		}
	}
	// Beside named pages such a file is no page: the numbers must stay.
	path := filepath.Join(t.TempDir(), "b.cbz")
	write(t, path, zipWith(t, zipEntry{"1.jpg", page}, zipEntry{"0", page}))
	r := must(Open(path))
	defer r.Close()
	if got := r.PageNames(); !reflect.DeepEqual(got, []string{"1.jpg"}) {
		t.Error(got)
	}
}

func TestPack(t *testing.T) {
	useCBRCache(t, t.TempDir())
	page := jpegPage(t)
	one := zipWith(t, zipEntry{"01.jpg", page}, zipEntry{"02.jpg", page}, zipEntry{"ComicInfo.xml", []byte("<ComicInfo><Number>1</Number></ComicInfo>")})
	pack := func(entries ...zipEntry) string {
		path := filepath.Join(t.TempDir(), "Saga 1-10.cbz")
		write(t, path, zipWith(t, entries...))
		return path
	}
	all := []string{"Saga 2/01.jpg", "Saga 2/02.jpg", "Saga 10/01.jpg", "Saga 10/02.jpg"}
	for name, c := range map[string]struct {
		path  string
		pages []string
		info  string
		front int
	}{
		"two":           {pack(zipEntry{"Saga 10.cbz", one}, zipEntry{"Saga 2.cbz", one}), all, "", 2},
		"with a cover":  {pack(zipEntry{"cover.jpg", page}, zipEntry{"Saga 10.cbz", one}, zipEntry{"Saga 2.cbz", one}), append([]string{"cover.jpg"}, all...), "", 1},
		"one damaged":   {pack(zipEntry{"Saga 1.cbz", []byte("PK\x03\x04 no")}, zipEntry{"Saga 10.cbz", one}, zipEntry{"Saga 2.cbz", one}), all, "", 2},
		"with details":  {pack(zipEntry{"ComicInfo.xml", []byte("<ComicInfo/>")}, zipEntry{"Saga 10.zip", one}, zipEntry{"Saga 2.cbz", one}), all, "<ComicInfo/>", 2},
		"a RAR in it":   {pack(zipEntry{"Saga 2.cbr", rar4([2]string{"01.jpg", string(page)})}), []string{"Saga 2/01.jpg"}, "", 1},
		"a named wrong": {pack(zipEntry{"Saga 2.cbz", rar4([2]string{"01.jpg", string(page)})}), []string{"Saga 2/01.jpg"}, "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			for range 2 { // the second time from what was unpacked
				r, err := Open(c.path)
				if err != nil {
					t.Fatal(err)
				}
				if got := r.PageNames(); !reflect.DeepEqual(got, c.pages) || string(r.ComicInfoXML()) != c.info {
					t.Fatalf("%q, %q", got, r.ComicInfoXML())
				}
				for i := range c.pages {
					wantTwoTone(t, r, i)
				}
				r.Close()
			}
			if _, err := Inspect(c.path); err != nil && name != "one damaged" {
				t.Error(err)
			}
			useCBRCache(t, t.TempDir()) // nothing unpacked
			f, err := OpenFront(c.path, 9)
			if err != nil {
				t.Fatal(err)
			}
			if f.PageCount() != c.front || string(f.ComicInfoXML()) != c.info {
				t.Errorf("front: %d pages, %q", f.PageCount(), f.ComicInfoXML())
			}
			wantTwoTone(t, f, 0)
			f.Close()
		})
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "lcs-pack-*")); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}

	// A comic with another inside as an extra stays that comic.
	r := must(Open(pack(zipEntry{"1.jpg", page}, zipEntry{"2.jpg", page}, zipEntry{"extra.cbz", one})))
	defer r.Close()
	if r.PageCount() != 2 {
		t.Errorf("%q", r.PageNames())
	}
	// A pack in a pack isn't followed: one can hold itself.
	if _, err := Open(pack(zipEntry{"a.cbz", zipWith(t, zipEntry{"b.cbz", one})})); err == nil {
		r := must(Open(pack(zipEntry{"a.cbz", zipWith(t, zipEntry{"b.cbz", one})})))
		if r.PageCount() != 0 {
			t.Error("followed")
		}
	}
	for _, bad := range []string{pack(zipEntry{"a.cbz", []byte("no")}, zipEntry{"b.cbz", nil})} {
		if _, err := Open(bad); err == nil {
			t.Error("a pack with no good comic opened")
		}
	}
}

func setLimit[T any](t *testing.T, at *T, to T) {
	was := *at
	*at = to
	t.Cleanup(func() { *at = was })
}

// One page that unpacks to more than any page has is refused; the others show.
func TestPageTooLarge(t *testing.T) {
	useCBRCache(t, t.TempDir())
	setLimit(t, &maxPageBytes, 1<<20)
	page := jpegPage(t)
	bomb := append([]byte("\xff\xd8\xff"), make([]byte, 5<<20)...)
	dir := t.TempDir()
	files := zipWith(t, zipEntry{"1.jpg", bomb}, zipEntry{"2.jpg", page})
	lying := bytes.Clone(files) // says that it is small
	size := binary.LittleEndian.AppendUint32(nil, uint32(len(bomb)))
	at := bytes.LastIndex(lying, size)
	copy(lying[at:], []byte{10, 0, 0, 0})
	for name, data := range map[string][]byte{"a.cbz": files, "lying.cbz": lying, "b.cbr": files,
		"c.cbr": rar4([2]string{"1.jpg", string(bomb)}, [2]string{"2.jpg", string(page)})} {
		path := filepath.Join(dir, name)
		write(t, path, data)
		for _, open := range []func(string) (Reader, error){Open, func(p string) (Reader, error) { return OpenFront(p, 2) }} {
			r, err := open(path)
			if err != nil {
				t.Fatal(name, err)
			}
			if r.PageCount() != 2 {
				t.Fatalf("%s: %d pages", name, r.PageCount())
			}
			if _, _, err := r.PageAt(0); err == nil {
				t.Errorf("%s: no error", name)
			}
			wantTwoTone(t, r, 1)
			r.Close()
		}
	}
	r := must(Open(filepath.Join(dir, "c.cbr")))
	defer r.Close()
	if _, _, err := r.PageAt(0); !errors.Is(err, ErrTooLarge) {
		t.Error(err)
	}
}

func TestPictureTooLarge(t *testing.T) {
	big := encoded(t, func(w io.Writer) error { return png.Encode(w, image.NewRGBA(image.Rect(0, 0, 500, 500))) })
	if _, err := DecodePicture(big); err != nil {
		t.Fatal(err)
	}
	// Any size can be claimed; the products don't fit an integer.
	claims := bytes.Clone(big)
	binary.BigEndian.PutUint32(claims[16:], 1<<31-1)
	binary.BigEndian.PutUint32(claims[20:], 1<<31-1)
	setLimit(t, &maxPictureBytes, 500*500*4-1)
	for _, data := range [][]byte{big, claims} {
		if img, err := DecodePicture(data); err == nil {
			t.Error("decoded", img.Bounds())
		}
	}
}

func TestJPEGBytesPerPixel(t *testing.T) {
	plain := jpegPage(t) // colours at half the size
	if got := jpegBytesPerPixel(plain); got != 1.5 {
		t.Error(got)
	}
	i := bytes.Index(plain, []byte{0xff, 0xc0})
	progressive := bytes.Clone(plain)
	progressive[i+1] = 0xc2
	if got := jpegBytesPerPixel(progressive); got != 7.5 {
		t.Error(got)
	}
	for n := range len(plain) {
		jpegBytesPerPixel(plain[:n]) // must not panic
	}
	if got := jpegBytesPerPixel([]byte("GIF89a, a picture of another kind")); got != 0 {
		t.Error(got)
	}
}

func TestMorePagesMap(t *testing.T) {
	for _, c := range []struct {
		names string
		want  []int
	}{
		{"1.jpg 2.jfif 3.jpg 4.tif 5.jpg", []int{0, 2, 4}},
		{"1.jpg 2.jpg 3.jxl", nil},
		{"1.jpg 2.avif 3.jpg", nil},
		{"1.jpg cover.jpg", nil},
		{"1.jxl 2.jxl", nil},
	} {
		if got := MorePagesMap(strings.Fields(c.names)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.names, got, c.want)
		}
	}
	// The earlier numberings didn't have them either.
	if got := CoverPageMap(strings.Fields("1.jpg 2.bmp cover.jpg")); !reflect.DeepEqual(got, []int{1, 0}) {
		t.Error(got)
	}
}

// What is wrong with one comic of a pack leaves the others as they are.
func TestPackWithDamage(t *testing.T) {
	pages := tenPages()
	plain := func(name string, p [2]string) zipEntry { return zipEntry{name, []byte(p[1])} }
	good := zipWith(t, plain("1.jpg", pages[8]), plain("2.jpg", pages[9]))
	stored := zipOf(t, 0, zip.Store, pages[:3]...)
	cut := stored[:bytes.Index(stored, []byte(pages[2][1]))+100]
	flaw := rar4(pages[3:6]...)
	flaw[bytes.Index(flaw, []byte(pages[4][1]))+1000] ^= 0xff
	pack := zipWith(t, zipEntry{"a.cbz", cut}, zipEntry{"b.cbr", flaw}, zipEntry{"c.cbz", good})
	want := []string{pages[0][1], pages[1][1], pages[3][1], "", pages[5][1], pages[8][1], pages[9][1]}
	for _, cache := range []string{"", t.TempDir()} {
		useCBRCache(t, cache)
		path := filepath.Join(t.TempDir(), "pack.cbz")
		write(t, path, pack)
		for range 2 {
			r := must(Open(path))
			if got := shown(t, r); !reflect.DeepEqual(got, want) {
				t.Fatalf("%q: %d pages, %.10q", cache, len(got), got)
			}
			if _, bad := Flaws(r); !reflect.DeepEqual(bad, []int{3}) {
				t.Errorf("%q: damaged %v", cache, bad)
			}
			r.Close()
		}
		if names, err := PageNames(path); err != nil || len(names) != 7 || names[0] != "a/page 01.jpg" {
			t.Errorf("%q %v", names, err)
		}
	}
}

// A comic that was cut off and has pages with odd names is both at once.
func TestCutOffWithOddNames(t *testing.T) {
	page := string(jpegPage(t))
	whole := zipOf(t, 0, zip.Store, [2]string{"1", page}, [2]string{"2", page}, [2]string{"3", page})
	tarred := tarOf([2]string{"1", page}, [2]string{"2", page}, [2]string{"3", page})
	for name, data := range map[string][]byte{"a.cbz": whole, "a.cbr": whole, "a.cbt": tarred} {
		useCBRCache(t, t.TempDir())
		path := filepath.Join(t.TempDir(), name)
		write(t, path, data[:bytes.LastIndex(data, []byte(page))+50])
		r, err := Open(path)
		if err != nil {
			t.Error(name, err)
			continue
		}
		if cut, _ := Flaws(r); r.PageCount() != 2 || !cut {
			t.Errorf("%s: %d pages, cut %v", name, r.PageCount(), cut)
		}
		r.Close()
		if names, err := PageNames(path); err != nil || !reflect.DeepEqual(names, []string{"1", "2"}) {
			t.Errorf("%s: %q %v", name, names, err)
		}
	}
}

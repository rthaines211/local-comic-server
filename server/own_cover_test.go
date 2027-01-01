package server

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func plain(w, h int, c color.Color) image.Image {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(m, m.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	return m
}

func jpegOf(m image.Image) []byte {
	var b bytes.Buffer
	_ = jpeg.Encode(&b, m, nil)
	return b.Bytes()
}

func pngOf(m image.Image) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

// Task 994.
func TestACoverOfSomeonesOwn(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Saga")
	os.MkdirAll(dir, 0o755)
	page := jpegOf(plain(60, 90, color.RGBA{0, 0, 255, 255}))
	for _, n := range []string{"Saga 001.cbz", "Saga 002.cbz"} {
		f, err := os.Create(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		w, _ := zw.Create("1.jpg")
		w.Write(page)
		zw.Close()
		f.Close()
	}
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	mustScan(t, srv, root)
	srv.ComicDirs = []string{root}
	srv.AuthOff = true
	one, two := store.PathToID("Saga/Saga 001.cbz"), store.PathToID("Saga/Saga 002.cbz")
	file, _ := os.ReadFile(filepath.Join(dir, "Saga 001.cbz"))

	color := func(path string) (string, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		srv.NewRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		m, err := jpeg.Decode(rec.Body)
		if err != nil {
			t.Fatalf("%s: %d %v", path, rec.Code, err)
		}
		r, _, b, _ := m.At(5, 5).RGBA()
		if r > b {
			return "red", rec
		}
		return "blue", rec
	}
	see := func(when, comic, other, series string) {
		t.Helper()
		for path, want := range map[string]string{"/comics/" + one + "/cover": comic, "/comics/" + two + "/cover": other, "/library/saga/cover": series} {
			if is, _ := color(path); is != want {
				t.Errorf("%s: %s is %s, want %s", when, path, is, want)
			}
		}
	}
	see("at first", "blue", "blue", "blue")

	red := pngOf(plain(1000, 1500, colorRed))
	var d struct{ Was string }
	before := time1970(t, srv, "saga")
	if code := call(t, srv, "PUT", "/comics/"+one+"/cover", string(red), &d); code != 200 || d.Was != "" {
		t.Fatal(code, d)
	}
	see("the first comic has one", "red", "blue", "red")
	if !before(t) {
		t.Error("a device doesn't get the series again")
	}
	var detail SeriesDetailResponse
	call(t, srv, "GET", "/library/saga", "", &detail)
	if i := detail.Issues[0]; !i.OwnCover || !strings.Contains(i.CoverURL, "/cover?v=") || detail.Issues[1].OwnCover || detail.Issues[1].CoverURL != "/comics/"+two+"/cover" || detail.OwnCover {
		t.Errorf("%+v", detail)
	}
	if is, _ := color(detail.Issues[0].CoverURL); is != "red" {
		t.Error(is)
	}
	_, rec := color("/comics/" + one + "/cover")
	req := httptest.NewRequest(http.MethodGet, "/comics/"+one+"/cover", nil)
	req.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	rec = httptest.NewRecorder()
	if srv.NewRouter().ServeHTTP(rec, req); rec.Code != 304 {
		t.Errorf("asked again: %d", rec.Code)
	}

	// Taken away, and put back from what the answer held: not a bit is lost.
	if code := call(t, srv, "DELETE", "/comics/"+one+"/cover", "", &d); code != 200 || d.Was == "" {
		t.Fatal(code)
	}
	see("taken away", "blue", "blue", "blue")
	was, _ := base64.StdEncoding.DecodeString(d.Was)
	call(t, srv, "PUT", "/comics/"+one+"/cover", string(was), nil)
	if c, _ := srv.Store.ComicCover(one); c == nil || !bytes.Equal(c.Picture, was) {
		t.Error("another picture came back")
	}
	call(t, srv, "DELETE", "/comics/"+one+"/cover", "", nil)

	call(t, srv, "PUT", "/library/saga/cover/picture", string(red), nil)
	see("the series has one", "blue", "blue", "red")
	detail = SeriesDetailResponse{}
	call(t, srv, "GET", "/library/saga", "", &detail)
	if !detail.OwnCover {
		t.Error("the series doesn't say so")
	}
	// It goes along to another name, and a scan leaves it.
	if err := srv.Store.MigrateComicIDFull(two, store.PathToID("Saga/Saga 2.cbz"), "Saga 2.cbz"); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	if is, _ := color("/library/saga/cover"); is != "red" {
		t.Error("a scan took it away")
	}
	call(t, srv, "DELETE", "/library/saga/cover/picture", "", nil)
	if is, _ := color("/library/saga/cover"); is != "blue" {
		t.Error("it stayed")
	}

	for body, want := range map[string]int{"not a picture": 422, "": 422} {
		if code := call(t, srv, "PUT", "/comics/"+one+"/cover", body, nil); code != want {
			t.Errorf("%q: %d", body, code)
		}
	}
	if code := call(t, srv, "PUT", "/comics/none/cover", string(red), nil); code != 404 {
		t.Errorf("no such comic: %d", code)
	}
	if is, _ := os.ReadFile(filepath.Join(dir, "Saga 001.cbz")); !bytes.Equal(is, file) {
		t.Error("the comic changed")
	}
}

var colorRed = color.RGBA{255, 0, 0, 255}

// time1970 makes a series look old, and gives a function that says whether it was
// touched since.
func time1970(t *testing.T, srv *Server, id string) func(*testing.T) bool {
	t.Helper()
	if _, err := srv.Store.DB().Exec(`UPDATE series SET updated_at = '1970-01-02 00:00:00' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	return func(t *testing.T) bool {
		sr, err := srv.Store.GetSeries(id)
		if err != nil {
			t.Fatal(err)
		}
		return sr.UpdatedAt.Year() > 2000
	}
}

// A photo is stored as the camera was held. What is on top, left of the middle, is
// red in the picture as it should be seen.
func TestAPhotoIsTurnedUpright(t *testing.T) {
	want := image.NewRGBA(image.Rect(0, 0, 40, 60))
	draw.Draw(want, want.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(want, image.Rect(0, 0, 20, 30), image.NewUniform(colorRed), image.Point{}, draw.Src)
	// As the sensor has it for each way, which is the turn back.
	back := []int{0, 1, 2, 3, 4, 5, 8, 7, 6}
	for how := 1; how <= 8; how++ {
		raw := jpegOf(upside(want, back[how]))
		exif := append([]byte{0xff, 0xe1, 0, 34}, "Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00"...)
		exif = append(exif, byte(how), 0, 0, 0, 0, 0, 0)
		exif = exif[:36]
		photo := append(append([]byte{0xff, 0xd8}, exif...), raw[2:]...)
		if got := turned(photo); got != how {
			t.Fatalf("%d is read as %d", how, got)
		}
		m, err := jpeg.Decode(bytes.NewReader(photo))
		if err != nil {
			t.Fatal(err)
		}
		m = upside(m, turned(photo))
		_, g1, _, _ := m.At(8, 8).RGBA()
		_, g2, _, _ := m.At(32, 8).RGBA()
		_, g3, _, _ := m.At(8, 50).RGBA()
		if b := m.Bounds(); b.Dx() != 40 || b.Dy() != 60 || g1 > 0x4000 || g2 < 0xc000 || g3 < 0xc000 {
			t.Errorf("way %d: %v %x %x %x", how, b, g1, g2, g3)
		}
	}
	for n := range 60 { // cut anywhere
		turned(append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, 34}, make([]byte, n)...))
	}
}

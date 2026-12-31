package server

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand/v2"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// grainy is a page with grain, as a scan has: a flat one is small already.
func grainy(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = uint8(180 + rnd.IntN(40))
	}
	for x := range w {
		img.SetGray(x, h/2, color.Gray{})
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPagesAreMadeSmallerOnRequest(t *testing.T) {
	srv, _ := setupComicTest(t)
	srv.AuthOff = true
	root := srv.ComicDirs[0]
	pages := [][]byte{grainy(t, 2000, 3000), grainy(t, 3000, 2300), grainy(t, 1800, 9000), grainy(t, 1000, 1500), []byte("GIF89a no picture")}
	if err := os.MkdirAll(filepath.Join(root, "Wide"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(root, "Wide", "Wide 001.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for i, p := range pages {
		w, _ := z.Create([]string{"1.jpg", "2.jpg", "3.jpg", "4.jpg", "5.gif"}[i])
		w.Write(p)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	router := srv.NewRouter()
	id := pathToID("Wide/Wide 001.cbz")
	get := func(page, query, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/comics/"+id+"/pages/"+page+query, nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	for _, c := range []struct {
		name, page, query string
		w, h              int // 0: the page as it is
	}{
		{"a page", "0", "?width=1200", 1200, 1800},
		{"a spread keeps both its pages sharp", "1", "?width=1200", 2400, 1840},
		{"a long strip isn't cut", "2", "?width=900", 900, 4500},
		{"no wider than asked", "3", "?width=1200", 0, 0},
		{"too small to read", "0", "?width=5", minPageWidth, minPageWidth * 3 / 2},
		{"no width", "0", "", 0, 0},
		{"another app's own idea of it", "0", "?width={maxWidth}", 0, 0},
		{"a width past any page", "0", "?width=9223372036854775807", 0, 0},
		{"no picture", "4", "?width=1200", 0, 0},
	} {
		w := get(c.page, c.query, "")
		whole := pages[c.page[0]-'0']
		if w.Code != 200 {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
			continue
		}
		if c.w == 0 {
			if !bytes.Equal(w.Body.Bytes(), whole) {
				t.Errorf("%s: not the page as it is", c.name)
			}
			continue
		}
		got, err := jpeg.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
		if err != nil || got.Width != c.w || got.Height != c.h || w.Header().Get("Content-Type") != "image/jpeg" {
			t.Errorf("%s: %dx%d %v, want %dx%d", c.name, got.Width, got.Height, err, c.w, c.h)
		}
		if w.Body.Len() >= len(whole) {
			t.Errorf("%s: %d bytes of %d", c.name, w.Body.Len(), len(whole))
		}
	}

	// A device mustn't show the small page for the whole one, or the reverse.
	small, whole := get("0", "?width=1200", "").Header().Get("ETag"), get("0", "", "").Header().Get("ETag")
	if small == whole || get("0", "?width=1200", small).Code != 304 || get("0", "", small).Code != 200 {
		t.Errorf("ETags %s and %s", small, whole)
	}
}

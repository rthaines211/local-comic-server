package server

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func createTestImage(t *testing.T, path string, width, height int, format string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}

	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	switch format {
	case "png":
		png.Encode(f, img)
	case "jpeg":
		jpeg.Encode(f, img, &jpeg.Options{Quality: 90})
	}
}

func TestThumbnail(t *testing.T) {
	for _, c := range []struct {
		w, h   int
		format string
	}{{1200, 1800, "png"}, {800, 1200, "jpeg"}, {200, 300, "png"}} {
		path := filepath.Join(t.TempDir(), "page")
		createTestImage(t, path, c.w, c.h, c.format)
		src, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		data, err := thumbnail(src)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := jpeg.DecodeConfig(bytes.NewReader(data)); err != nil || got.Width != 300 || got.Height != 450 {
			t.Errorf("%dx%d %s became %dx%d, %v", c.w, c.h, c.format, got.Width, got.Height, err)
		}
	}
}

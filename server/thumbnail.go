package server

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/image/draw"

	"github.com/rthaines211/gutter-server/archive"
)

const (
	thumbnailWidth   = 300
	thumbnailQuality = 70
)

// thumbnail makes a page small (thumbnailWidth pixels wide), as a JPEG. Of a long
// strip it is the top.
func thumbnail(src io.Reader) ([]byte, error) {
	data, err := io.ReadAll(src)
	if err != nil {
		return nil, err
	}
	var small []byte
	err = archive.WithPicture(data, func(img image.Image) (err error) {
		img = upright(img)
		b := img.Bounds()
		if b.Empty() {
			return errors.New("an empty picture")
		}
		small, err = scaledJPEG(img, thumbnailWidth, b.Dy()*thumbnailWidth/b.Dx(), draw.ApproxBiLinear, thumbnailQuality)
		return err
	})
	return small, err
}

func scaledJPEG(img image.Image, w, h int, scaler draw.Scaler, quality int) ([]byte, error) {
	dst := image.NewRGBA(image.Rect(0, 0, w, max(h, 1)))
	scaler.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: quality})
	return out.Bytes(), err
}

// saveWhole writes a file in one step, so that nobody finds half of it.
func saveWhole(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), savingPattern)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

const savingPattern = ".saving-*.tmp"

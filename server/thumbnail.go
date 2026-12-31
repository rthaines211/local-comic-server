package server

import (
	"bytes"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	thumbnailWidth   = 300
	thumbnailQuality = 70
)

// GenerateThumbnail reads an image from src, resizes it to thumbnailWidth pixels wide
// (maintaining aspect ratio), and saves as JPEG to destPath.
func GenerateThumbnail(src io.Reader, destPath string) error {
	data, err := thumbnail(src)
	if err != nil {
		return err
	}
	return saveWhole(destPath, data)
}

func thumbnail(src io.Reader) ([]byte, error) {
	srcImg, _, err := image.Decode(src)
	if err != nil {
		return nil, err
	}

	srcBounds := srcImg.Bounds()
	srcW := srcBounds.Dx()
	srcH := srcBounds.Dy()

	dstW := thumbnailWidth
	dstH := srcH * dstW / srcW

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), srcImg, srcBounds, draw.Over, nil)

	var out bytes.Buffer
	err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: thumbnailQuality})
	return out.Bytes(), err
}

// saveWhole writes a file in one step, so that nobody finds half of it.
func saveWhole(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".saving-*.tmp")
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

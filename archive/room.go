package archive

import (
	"bytes"
	"context"
	"image"

	"golang.org/x/sync/semaphore"
)

// pictureRoom is the memory that all pictures being worked on may take
// together. However many covers and previews are asked for, those there is no
// room for wait. It fits the largest picture DecodePicture takes, alone.
const pictureRoom = 640 << 20

var room = semaphore.NewWeighted(pictureRoom)

// WithPicture decodes a page, as DecodePicture does, and calls use with it. The
// picture's memory counts until use returns, so use must not keep it, nor call
// WithPicture or PageAt, which can wait for the same room.
func WithPicture(data []byte, use func(image.Image) error) error {
	n := roomFor(data)
	room.Acquire(context.Background(), n) // fails only when its context ends
	defer room.Release(n)
	img, err := DecodePicture(data)
	if err != nil {
		return err
	}
	return use(img)
}

// roomFor is how much of pictureRoom the picture in data takes: with the smaller
// or repainted one made from it, and with what its decoder needs on the side.
func roomFor(data []byte) int64 {
	var n float64
	switch pictureType(data) {
	case typeJXL, "image/avif":
		// Even its size takes a decoder that sets aside memory of its own.
		n = pictureRoom / wasmAtOnce
		if len(data) > 8<<20 {
			n = pictureRoom
		}
	default:
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return 1 // DecodePicture gives the same error
		}
		n = 2 * pictureBytes(cfg, data)
	}
	return int64(max(1, min(n, pictureRoom)))
}

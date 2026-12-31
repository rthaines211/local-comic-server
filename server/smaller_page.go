package server

import (
	"bytes"
	"context"
	"image"
	"net/http"
	"runtime"
	"strconv"

	"golang.org/x/image/draw"

	"github.com/rthaines211/gutter-server/archive"
)

// Below minPageWidth the words in a balloon can't be read any more.
const (
	minPageWidth       = 320
	smallerPageQuality = 80
)

// smallerPages is how many pages are made smaller at once. Each takes a core,
// and some 50 MB for a large scan; a reader asks for several pages ahead.
var smallerPages = make(chan struct{}, max(1, runtime.NumCPU()/2))

// widthAsked is the width in ?width=, 0 for the page as it is. A width that
// makes no sense is no reason to refuse the page.
func widthAsked(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("width"))
	if err != nil || n <= 0 {
		return 0
	}
	return min(max(n, minPageWidth), 1<<16)
}

// smallerPage makes a page width pixels wide, as a JPEG. A spread gets twice
// that, or each of its two pages would be half as sharp as the others. nil when
// the page itself is the better answer: it is no wider, can't be decoded, or
// wouldn't take less data.
func smallerPage(ctx context.Context, data []byte, width int) []byte {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	w, h := cfg.Width, cfg.Height
	if w > h {
		width *= 2
	}
	if w <= width {
		return nil
	}
	select {
	case smallerPages <- struct{}{}:
		defer func() { <-smallerPages }()
	case <-ctx.Done():
		return nil
	}
	var small []byte
	err = archive.WithPicture(data, func(img image.Image) (err error) {
		small, err = scaledJPEG(img, width, h*width/w, draw.CatmullRom, smallerPageQuality)
		return err
	})
	if err != nil || len(small) >= len(data) {
		return nil
	}
	return small
}

package server

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	xdraw "golang.org/x/image/draw"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/metadata"
)

const (
	coverWidth   = 700 // SpinRack shows a cover this wide
	coverQuality = 75

	// When the first page is damaged, how many to try.
	coverPages = 5
	// How many pages after a wide first one to measure.
	nextPages = 4
)

// coverSource is an open comic to make a cover from.
type coverSource struct {
	path        string
	pages       int
	page        func(i int) (io.ReadCloser, string, error)
	size        func(i int) (w, h int) // without WithPicture; nil: from the page itself
	rightToLeft bool
	marked      int           // the page its details say is the front cover, 0 for none
	decoding    chan struct{} // nil, or takes one for each picture being decoded
}

func (c coverSource) decode(data []byte, use func(image.Image) error) error {
	if c.decoding != nil {
		c.decoding <- struct{}{}
		defer func() { <-c.decoding }()
	}
	return archive.WithPicture(data, use)
}

func coverSourceOf(path string, r archive.Reader) coverSource {
	c := coverSource{path: path, pages: r.PageCount()}
	c.page = func(i int) (io.ReadCloser, string, error) { return archive.AnyPage(r, i) }
	if s, ok := r.(interface{ PageSize(int) (w, h int) }); ok {
		c.size = s.PageSize
	} else if o, ok := r.(interface {
		OpenPage(int) (io.ReadCloser, error)
	}); ok {
		c.size = func(i int) (w, h int) { return sizeIn(o.OpenPage(i)) }
	}
	if e, ok := r.(*archive.EPUBReader); ok {
		c.rightToLeft = e.RightToLeft
	}
	if info, err := metadata.ParseComicInfo(r.ComicInfoXML()); err == nil {
		ownPages(path, info)
		c.rightToLeft = c.rightToLeft || info.RightToLeft
		c.marked = info.FrontCover
	}
	return c
}

// coverPicture is what a comic gives for a cover.
type coverPicture struct {
	data        []byte
	contentType string
	made        bool // small, to be saved; else a page as it is, for want of better
}

var errNoCoverPage = errors.New("no page that can be a cover")

// makeCover makes a cover from the page its details say is the front cover, else
// from the first page that isn't damaged. If there is
// none, or the page is of a kind only the device may know, it gives the first
// page as it is, with errNoCoverPage.
func makeCover(c coverSource) (coverPicture, error) {
	var whole coverPicture
	err := fmt.Errorf("%s: %w", filepath.Base(c.path), archive.ErrEmpty)
	var tries []int
	if c.marked > 0 {
		tries = append(tries, c.marked)
	}
	for i := range min(c.pages, coverPages) {
		tries = append(tries, i)
	}
	for n, i := range tries {
		data, contentType, perr := c.read(i)
		if perr != nil {
			if whole.data == nil {
				err = perr
			}
			continue
		}
		if whole.data == nil {
			whole = coverPicture{data: data, contentType: contentType}
			err = errNoCoverPage
		}
		var small []byte
		var serr error
		derr := c.decode(data, func(img image.Image) error {
			small, serr = smallCover(c.front(img, i))
			return nil
		})
		if derr != nil {
			log.Printf("cover of %s: page %d: %v", filepath.Base(c.path), i+1, derr)
			var j jpeg.UnsupportedError
			var p png.UnsupportedError
			if n == 0 && (errors.As(derr, &j) || errors.As(derr, &p)) {
				break // nothing is wrong with it
			}
			continue
		}
		if serr != nil {
			return whole, serr
		}
		return coverPicture{small, "image/jpeg", true}, nil
	}
	return whole, err
}

func (c coverSource) read(i int) ([]byte, string, error) {
	rc, contentType, err := c.page(i)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	return data, contentType, err
}

// front is the front of a cover that was scanned with the back beside it: the
// right side, or the left in a comic read from right to left. The other pages
// say how wide one page is, and also whether this is a book of wide pages.
func (c coverSource) front(img image.Image, i int) image.Image {
	b := img.Bounds()
	if b.Dx()*10 <= b.Dy()*11 {
		return img
	}
	var upright []float64
	wide := 0
	from := i + 1
	if from >= min(c.pages, coverPages) { // far in, or at the end
		from = 0
	}
	for n := from; n < min(c.pages, from+nextPages); n++ {
		w, h := c.pageSize(n)
		switch {
		case w == 0 || h == 0:
		case w > h:
			wide++
		default:
			upright = append(upright, float64(w)/float64(h))
		}
	}
	if len(upright) == 0 || wide > len(upright) {
		return img
	}
	slices.Sort(upright)
	w := min(b.Dx()/2, int(upright[len(upright)/2]*float64(b.Dy())+.5))
	if c.rightToLeft {
		return part(img, image.Rect(b.Min.X, b.Min.Y, b.Min.X+w, b.Max.Y))
	}
	return part(img, image.Rect(b.Max.X-w, b.Min.Y, b.Max.X, b.Max.Y))
}

// isStrip reports whether a picture is one long strip, as the pages of web comics
// are, and not a page. The tallest pages are made for phones, a bit over twice as
// tall as wide.
func isStrip(w, h int) bool { return float64(h) > float64(w)*2.5 }

// upright is a picture, or the top of a strip in the shape of a cover.
func upright(img image.Image) image.Image {
	b := img.Bounds()
	if !isStrip(b.Dx(), b.Dy()) {
		return img
	}
	return part(img, image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+(b.Dx()*3+1)/2))
}

func part(img image.Image, side image.Rectangle) image.Image {
	if s, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return s.SubImage(side)
	}
	out := image.NewRGBA(image.Rect(0, 0, side.Dx(), side.Dy()))
	draw.Draw(out, out.Bounds(), img, side.Min, draw.Src)
	return out
}

func (c coverSource) pageSize(i int) (w, h int) {
	if c.size != nil {
		return c.size(i)
	}
	rc, _, err := c.page(i)
	return sizeIn(rc, err)
}

func sizeIn(rc io.ReadCloser, err error) (w, h int) {
	if err != nil {
		return 0, 0
	}
	defer rc.Close()
	cfg, _, err := image.DecodeConfig(rc)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func smallCover(img image.Image) ([]byte, error) {
	img = upright(img)
	b := img.Bounds()
	if b.Empty() {
		return nil, errors.New("an empty picture")
	}
	w := min(coverWidth, b.Dx()) // larger wouldn't be sharper
	h := b.Dy() * w / b.Dx()
	return scaledJPEG(img, w, h, xdraw.BiLinear, coverQuality)
}

// A saved cover has a note in it, as a JPEG comment, of how it was made and from
// which file. One without it, or with another, is out of date.
const coverHow = "lcs-cover 3 "

// coverNote is the note for a cover made from the comic with this stamp.
func coverNote(stamp string) string { return coverHow + stamp }

func withNote(data []byte, note string) []byte {
	n := len(note) + 2
	out := append([]byte{0xff, 0xd8, 0xff, 0xfe, byte(n >> 8), byte(n)}, note...)
	return append(out, data[2:]...)
}

// splitNote takes a saved cover apart. note is "" when it has none.
func splitNote(data []byte) (note string, picture []byte) {
	if len(data) < 6 || !bytes.Equal(data[:4], []byte{0xff, 0xd8, 0xff, 0xfe}) {
		return "", data
	}
	end := 4 + int(data[4])<<8 + int(data[5])
	if end < 6 || end > len(data) {
		return "", data
	}
	return string(data[6:end]), append([]byte{0xff, 0xd8}, data[end:]...)
}

// noteOf reads the note of the cover saved at path. ok is false without a cover.
// A strip's is "", so that it is made again: covers had that shape once.
func noteOf(path string) (note string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	head := make([]byte, 1024) // up to the size, in what LCS saves
	n, _ := io.ReadFull(f, head)
	note, _ = splitNote(head[:n])
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(head[:n])); err == nil && isStrip(cfg.Width, cfg.Height) {
		note = ""
	}
	return note, true
}

// upToDate reports whether a cover with this note is as it would be made now,
// from the file with this stamp ("" when that isn't known).
func upToDate(note, stamp string) bool {
	from, ok := strings.CutPrefix(note, coverHow)
	return ok && (stamp == "" || from == stamp)
}

// comicStamp is the stamp of a comic's file as it is now. It is the same as
// noteStamp of what a scan notes.
func comicStamp(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return "unknown"
	}
	return noteStamp(fi.Size(), fi.ModTime().UnixMilli())
}

func noteStamp(size, mtime int64) string {
	if size == 0 || mtime == 0 {
		return ""
	}
	return fmt.Sprintf("%d %d", size, mtime)
}

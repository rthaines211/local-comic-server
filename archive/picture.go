package archive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// maxPageBytes is the most one page may take, unpacked. The largest honest ones
// are uncompressed 16-bit scans of about 150 MB; a file made to do harm can
// unpack to any size. A var for tests.
var maxPageBytes int64 = 256 << 20

// maxPictureBytes is the most memory a picture may take to be decoded here, for
// a cover, a preview or another format. It is enough for 160 megapixels; a page
// scanned at 600 dpi has 26. The page itself is sent whatever its size. A var
// for tests.
var maxPictureBytes float64 = 640 << 20

// The content types of the picture kinds that no reader app is sure to show.
// Their pages go out as JPEG.
const (
	typeJXL  = "image/jxl"
	typeBMP  = "image/bmp"
	typeTIFF = "image/tiff"
	typeHEIC = "image/heic"
)

// imageExts are the endings of a page's name, and what they stand for when the
// page's own first bytes don't say.
var imageExts = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
	".avif": "image/avif",

	// Since the numbering that MorePagesMap leads to.
	".jfif": "image/jpeg",
	".jpe":  "image/jpeg",
	".jxl":  typeJXL,
	".bmp":  typeBMP,
	".tif":  typeTIFF,
	".tiff": typeTIFF,
	".heic": typeHEIC,
	".heif": typeHEIC,
}

func isImageName(name string) bool {
	return imageExts[strings.ToLower(filepath.Ext(name))] != ""
}

// pictureHead is how much of a file pictureType looks at.
const pictureHead = 64

// pictureType is the content type of the picture that starts with head, or "".
func pictureType(head []byte) string {
	s := string(head[:min(len(head), pictureHead)])
	for _, k := range []struct{ magic, is string }{
		{"\xff\xd8\xff", "image/jpeg"},
		{"\x89PNG\r\n\x1a\n", "image/png"},
		{"GIF87a", "image/gif"},
		{"GIF89a", "image/gif"},
		{"II*\x00", typeTIFF},
		{"MM\x00*", typeTIFF},
		{"\xff\x0a", typeJXL},
		{"\x00\x00\x00\x0cJXL \r\n\x87\n", typeJXL},
	} {
		if strings.HasPrefix(s, k.magic) {
			return k.is
		}
	}
	switch {
	case len(s) >= 12 && s[:4] == "RIFF" && s[8:12] == "WEBP":
		return "image/webp"
	case len(s) >= 18 && s[:2] == "BM" && s[6:10] == "\x00\x00\x00\x00" && s[15:18] == "\x00\x00\x00":
		return typeBMP
	case len(s) >= 16 && s[4:8] == "ftyp":
		// The first brand can be mif1, which is any picture kept this way; the
		// ones after it tell.
		brands := s[8:min(len(s), max(16, int(binary.BigEndian.Uint32(head))))]
		for i := 0; i+4 <= len(brands); i += 4 {
			switch brands[i : i+4] {
			case "avif", "avis":
				return "image/avif"
			case "heic", "heix", "heim", "heis", "hevc", "hevx":
				return typeHEIC
			}
		}
	}
	return ""
}

// readPage reads one page's file. size is what its archive says it will be.
func readPage(r io.Reader, size uint64) ([]byte, error) {
	if size > uint64(maxPageBytes) {
		return nil, fmt.Errorf("a page of %d MB: %w", size>>20, ErrTooLarge)
	}
	var b bytes.Buffer
	b.Grow(int(min(size, 64<<20)) + bytes.MinRead) // the archive may lie
	if _, err := b.ReadFrom(io.LimitReader(r, maxPageBytes+1)); err != nil {
		return nil, err
	}
	if int64(b.Len()) > maxPageBytes {
		return nil, fmt.Errorf("a page over %d MB: %w", maxPageBytes>>20, ErrTooLarge)
	}
	return b.Bytes(), nil
}

// pageLimit passes on what is written to it, up to maxPageBytes.
type pageLimit struct {
	w io.Writer
	n int64
}

func (l *pageLimit) Write(b []byte) (int, error) {
	if l.n += int64(len(b)); l.n > maxPageBytes {
		return 0, fmt.Errorf("a page over %d MB: %w", maxPageBytes>>20, ErrTooLarge)
	}
	return l.w.Write(b)
}

// servePage is what PageAt gives for a page's file: the file as it is, or as a
// JPEG when it is of a kind that readers may not know. named is the content type
// by its name.
func servePage(data []byte, named string) (io.ReadCloser, string) {
	is := pictureType(data)
	if is == "" {
		is = named
	}
	switch is {
	case typeJXL, typeBMP, typeTIFF, typeHEIC:
		jpg, err := toJPEG(data, is)
		if err == nil {
			data, is = jpg, "image/jpeg"
		} else { // an iPad knows more kinds than this server
			log.Printf("sending a page as %s: %v", is, err)
		}
	}
	return io.NopCloser(bytes.NewReader(data)), is
}

// converting bounds the memory for whole pages.
var converting = make(chan struct{}, min(4, max(1, runtime.NumCPU()/2)))

func toJPEG(data []byte, is string) ([]byte, error) {
	converting <- struct{}{}
	defer func() { <-converting }()
	if is == typeHEIC {
		return appleJPEG(data)
	}
	var out bytes.Buffer
	var bad error // from writing it, not from reading it
	err := WithPicture(data, func(img image.Image) error {
		bad = writeJPEG(&out, img)
		return nil
	})
	if err != nil && !errors.Is(err, ErrTooLarge) {
		if jpg, aerr := appleJPEG(data); aerr == nil {
			return jpg, nil
		}
	}
	return out.Bytes(), cmp.Or(err, bad)
}

func writeJPEG(w io.Writer, img image.Image) error {
	if n, ok := img.(*image.NRGBA); ok && n.Opaque() { // the same bytes, then
		img = &image.RGBA{Pix: n.Pix, Stride: n.Stride, Rect: n.Rect}
	}
	switch i := img.(type) {
	case *image.Gray, *image.YCbCr:
	case *image.RGBA:
		if !i.Opaque() {
			img = onPaper(img)
		}
	default:
		img = onPaper(img)
	}
	return jpeg.Encode(w, img, &jpeg.Options{Quality: 92})
}

// onPaper puts a picture on white, because JPEG has no see-through.
func onPaper(img image.Image) image.Image {
	b := img.Bounds()
	page := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(page, page.Rect, image.White, image.Point{}, draw.Src)
	draw.Draw(page, page.Rect, img, b.Min, draw.Over)
	return page
}

var errNoApple = errors.New("only a Mac can read this kind of picture")

// appleJPEG has macOS turn a picture into a JPEG. That is how HEIC is read: its
// patents make a decoder of our own a bad idea, and every Mac has one. A var for
// tests.
var appleJPEG = func(data []byte) ([]byte, error) {
	if runtime.GOOS != "darwin" {
		return nil, errNoApple
	}
	dir, err := os.MkdirTemp("", "lcs-picture-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out.jpg")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	said, err := exec.CommandContext(ctx, "/usr/bin/sips", "-s", "format", "jpeg", "-s", "formatOptions", "90", in, "--out", out).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("sips: %w: %.200s", err, said)
	}
	jpg, err := os.ReadFile(out) // it can fail and still say all is well
	if err != nil {
		return nil, fmt.Errorf("sips: %.200s", said)
	}
	return jpg, nil
}

// DecodePicture is image.Decode for a page: one that would take too much memory
// gives ErrTooLarge, and one that trips its decoder an error. WithPicture is the
// one to use wherever many can be asked for at once.
func DecodePicture(data []byte) (img image.Image, err error) {
	defer func() {
		if p := recover(); p != nil {
			img, err = nil, fmt.Errorf("damaged picture: %v", p)
		}
	}()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if n := pictureBytes(cfg, data); n > maxPictureBytes {
		return nil, fmt.Errorf("a picture of %d by %d: %w", cfg.Width, cfg.Height, ErrTooLarge)
	}
	img, _, err = image.Decode(bytes.NewReader(data))
	return img, err
}

// pictureBytes is about how much memory it takes to decode the picture in data.
// A float, because a made-up width times a made-up height fits no integer.
func pictureBytes(cfg image.Config, data []byte) float64 {
	pixels := float64(cfg.Width) * float64(cfg.Height)
	if n := jpegBytesPerPixel(data); n > 0 {
		return pixels * n
	}
	switch cfg.ColorModel {
	case color.GrayModel:
		return pixels
	case color.Gray16Model:
		return pixels * 2
	case color.YCbCrModel:
		return pixels * 3
	case color.RGBA64Model, color.NRGBA64Model:
		return pixels * 8
	}
	if _, ok := cfg.ColorModel.(color.Palette); ok {
		return pixels
	}
	return pixels * 4
}

// jpegBytesPerPixel finds a JPEG's frame header. A progressive one is held as
// four-byte numbers until its end. 0 when data is no JPEG.
func jpegBytesPerPixel(data []byte) float64 {
	if len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
		return 0
	}
	for i := 2; i+9 < len(data); {
		if data[i] != 0xff {
			i++ // stray bytes; decoders skip them too
			continue
		}
		m := data[i+1]
		if m == 0xff || m == 0 || m >= 0xd0 && m <= 0xd8 {
			i++
			continue
		}
		size := int(data[i+2])<<8 | int(data[i+3])
		if m < 0xc0 || m > 0xc2 { // not a frame Go decodes
			i += 2 + size
			continue
		}
		parts := int(data[i+9])
		if i+10+3*parts > len(data) {
			return 0
		}
		var all, most float64
		for p := range parts {
			hv := data[i+10+3*p+1]
			n := float64(hv>>4) * float64(hv&15)
			all, most = all+n, math.Max(most, n)
		}
		if most == 0 {
			return 0
		}
		if m == 0xc2 {
			all *= 5
		}
		return all / most
	}
	return 0
}

// heicConfig finds the size of a HEIC picture. It lists that of every part of
// it (tiles, a preview), so the largest is the picture's.
func heicConfig(data []byte) (image.Config, error) {
	cfg := image.Config{ColorModel: color.YCbCrModel}
	head := data[:min(len(data), 1<<20)]
	for {
		i := bytes.Index(head, []byte("ispe"))
		if i < 0 || i+16 > len(head) {
			break
		}
		w, h := int(binary.BigEndian.Uint32(head[i+8:])), int(binary.BigEndian.Uint32(head[i+12:]))
		if w <= 1<<16 && h <= 1<<16 && w*h > cfg.Width*cfg.Height {
			cfg.Width, cfg.Height = w, h
		}
		head = head[i+16:]
	}
	if cfg.Width == 0 {
		return cfg, errors.New("can't read this HEIC picture")
	}
	return cfg, nil
}

func init() {
	// Both of these need all of a picture, also for its size.
	register := func(name, magic string, read func(data []byte, sizeOnly bool) (image.Image, image.Config, error)) {
		all := func(r io.Reader, sizeOnly bool) (image.Image, image.Config, error) {
			data, err := readPage(r, 0)
			if err != nil {
				return nil, image.Config{}, err
			}
			return read(data, sizeOnly)
		}
		image.RegisterFormat(name, magic, func(r io.Reader) (image.Image, error) {
			img, _, err := all(r, false)
			return img, err
		}, func(r io.Reader) (image.Config, error) {
			_, cfg, err := all(r, true)
			return cfg, err
		})
	}
	register("jxl", "\xff\x0a", readJXL)
	register("jxl", "\x00\x00\x00\x0cJXL \r\n\x87\n", readJXL)
	register("heif", "????ftyp", func(data []byte, sizeOnly bool) (image.Image, image.Config, error) {
		if pictureType(data) != typeHEIC {
			return readAVIF(data, sizeOnly)
		}
		cfg, err := heicConfig(data)
		if err != nil || sizeOnly {
			return nil, cfg, err
		}
		jpg, err := appleJPEG(data)
		if err != nil {
			return nil, cfg, err
		}
		img, err := jpeg.Decode(bytes.NewReader(jpg))
		return img, cfg, err
	})
}

package archive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image/gif"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
)

// PageCheck is what reading a whole comic found.
type PageCheck struct {
	Pages   int
	Damaged []int // in the order pages are shown, from 0
	Cut     bool  // the end is missing
}

// CheckPages reads every page of the comic at path to its end, and changes
// nothing: it keeps no page either, so it needs no room on the disk. The error is
// for the comic as a whole, for Problem, or ctx's. Once ctx is done it reads no
// further, except in a 7z, which is unpacked in blocks.
//
// It notices what checksums tell, and a picture that stops too early. A picture
// that was already wrong when it was packed can pass, and so can a flaw in a PDF
// that the PDF engine draws around.
func CheckPages(ctx context.Context, path string) (PageCheck, error) {
	f := formatOf(path)
	switch {
	case f.unpacks(path):
		return checkUnpacked(ctx, path)
	case f == isPDF:
		return checkPDF(ctx, path)
	}
	r, err := Open(path)
	if err != nil {
		return PageCheck{}, err
	}
	defer r.Close()
	var z *CBZReader
	switch r := r.(type) {
	case *CBZReader:
		z = r
	case *EPUBReader:
		z = &r.CBZReader
	default:
		return PageCheck{}, fmt.Errorf("unsupported format: %s", path)
	}
	c := PageCheck{Pages: len(z.pages), Cut: z.Incomplete()}
	if c.Pages == 0 {
		return c, ErrEmpty
	}
	page := &pageReader{ctx: ctx}
	var first error
	for i, f := range z.pages {
		page.reset()
		err := func() error {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()
			_, err = io.Copy(page, rc)
			return err
		}()
		if err = page.verdict(err); err == nil {
			continue
		}
		if ctx.Err() != nil {
			return PageCheck{}, ctx.Err()
		}
		if problemOf(err) != Damaged {
			return PageCheck{}, fmt.Errorf("reading %s: %w", f.Name, err)
		}
		if first == nil {
			first = err
		}
		c.Damaged = append(c.Damaged, i)
	}
	return c.orAll(first)
}

// orAll is c, but the error of its first page when no page is any good.
func (c PageCheck) orAll(first error) (PageCheck, error) {
	if len(c.Damaged) == c.Pages {
		return PageCheck{}, first
	}
	return c, nil
}

// checkUnpacked goes by the rules of walkPages.
func checkUnpacked(ctx context.Context, path string) (PageCheck, error) {
	type entry struct {
		name string
		err  error
	}
	var pages []entry
	page := &pageReader{ctx: ctx}
	err := walkCBR(path, func(name string, write func(io.Writer) error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if isMacJunk(name) || !isImageName(name) {
			return nil
		}
		page.reset()
		err := page.verdict(write(page))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && problemOf(err) != Damaged {
			return fmt.Errorf("reading %s: %w", name, err)
		}
		pages = append(pages, entry{name, err})
		return nil
	})
	if ctx.Err() != nil {
		return PageCheck{}, ctx.Err()
	}
	c := PageCheck{Cut: errors.Is(err, ErrIncomplete)}
	if err != nil && !c.Cut {
		return PageCheck{}, err
	}
	if n := len(pages); c.Cut && n > 1 && pages[n-1].err != nil {
		pages = pages[:n-1] // the one it was cut in, which isn't shown
	}
	if c.Pages = len(pages); c.Pages == 0 {
		if c.Cut {
			return PageCheck{}, errors.New("cut off before its first page")
		}
		if err := lookDeeper(path); err != nil && !errors.Is(err, ErrUnsupported) {
			return PageCheck{}, err // unarr takes a lock for the end
		}
		return PageCheck{}, ErrEmpty
	}
	sort.SliceStable(pages, func(i, j int) bool { return PageLess(pages[i].name, pages[j].name) })
	var first error
	for i, p := range pages {
		if p.err != nil {
			if first == nil {
				first = p.err
			}
			c.Damaged = append(c.Damaged, i)
		}
	}
	if len(c.Damaged) > 0 || c.Cut {
		// unarr can't tell a damaged file from a drive that went away.
		if err := readThroughUntil(ctx, path); err != nil {
			return PageCheck{}, err
		}
	}
	return c.orAll(first)
}

func readThroughUntil(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 256<<10)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := f.Read(buf); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}

func checkPDF(ctx context.Context, path string) (PageCheck, error) {
	r, err := OpenPDF(path)
	if err != nil {
		return PageCheck{}, err
	}
	c := PageCheck{Pages: r.PageCount()}
	if c.Cut, err = cutPDF(path); err != nil {
		return PageCheck{}, err
	}
	var first error
	for i := range r.sizes {
		if ctx.Err() != nil {
			return PageCheck{}, ctx.Err()
		}
		err := r.tryPage(ctx, i)
		if ctx.Err() != nil {
			return PageCheck{}, ctx.Err()
		}
		if err == nil {
			continue
		}
		if problemOf(err) != Damaged {
			return PageCheck{}, fmt.Errorf("drawing page %d: %w", i, err)
		}
		if first == nil {
			first = err
		}
		c.Damaged = append(c.Damaged, i)
	}
	return c.orAll(first)
}

// tryPage draws a page small and keeps nothing. Someone who reads a PDF goes first.
func (r *PDFReader) tryPage(ctx context.Context, index int) error {
	size := r.sizes[index]
	if size[0] == 0 {
		return fmt.Errorf("%w: page has no size", ErrPDF)
	}
	err := withPDFTurn(r.path, pdfRenderTimeout, true, func() bool { return ctx.Err() != nil }, func(p pdfium.Pdfium, doc references.FPDF_DOCUMENT) error {
		res, err := p.RenderPageInPixels(&requests.RenderPageInPixels{
			Page:  requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: index}},
			Width: max(1, size[0]/4), Height: max(1, size[1]/4),
		})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrPDF, err)
		}
		res.Cleanup()
		return nil
	})
	if errors.Is(err, errPDFDone) {
		return ctx.Err()
	}
	return err
}

// cutPDF reports whether the mark at the end of a PDF is missing.
func cutPDF(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, err
	}
	tail := make([]byte, min(fi.Size(), 64<<10))
	if _, err := f.ReadAt(tail, fi.Size()-int64(len(tail))); err != nil && err != io.EOF {
		return false, err
	}
	return !bytes.Contains(tail, []byte("%%EOF")), nil
}

// pageReader takes one page after another, until ctx is done.
type pageReader struct {
	ctx  context.Context
	data []byte
	size int64
}

// A page larger than this isn't looked at as a picture: only read.
const maxCheckedPage = 128 << 20

func (p *pageReader) reset() { p.data, p.size = p.data[:0], 0 }

func (p *pageReader) Write(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	if p.size += int64(len(b)); p.size <= maxCheckedPage {
		p.data = append(p.data, b...)
	}
	return len(b), nil
}

// verdict is what is wrong with the page that was read, which gave err.
func (p *pageReader) verdict(err error) error {
	if err == nil && p.size <= maxCheckedPage && !wholePicture(p.data) {
		return errDamagedPage
	}
	return err
}

// wholePicture reports whether a picture is there to its end, without drawing it
// unless something looks wrong. One of a kind it doesn't know counts as whole.
func wholePicture(b []byte) bool {
	le, be := binary.LittleEndian, binary.BigEndian
	if len(b) == 0 {
		return false
	}
	switch kind := http.DetectContentType(b); {
	case kind == "image/jpeg":
		return wholeJPEG(b)
	case kind == "image/png":
		for at := 8; ; {
			if at+12 > len(b) {
				return false
			}
			n := int64(be.Uint32(b[at:]))
			if n > int64(len(b)-at-12) {
				return false
			}
			end := at + 8 + int(n)
			name := string(b[at+4 : at+8])
			// A capital letter: a picture can't be shown without it.
			if name[0] < 'a' && crc32.ChecksumIEEE(b[at+4:end]) != be.Uint32(b[end:]) {
				return false
			}
			if name == "IEND" {
				return true
			}
			at = end + 4
		}
	case kind == "image/gif":
		if bytes.HasSuffix(bytes.TrimRight(b, "\x00"), []byte{0x3b}) {
			return true
		}
		if c, err := gif.DecodeConfig(bytes.NewReader(b)); err == nil && int64(c.Width)*int64(c.Height) > maxCheckedPixels {
			return true
		}
		_, err := gif.Decode(bytes.NewReader(b))
		return err == nil
	case kind == "image/webp":
		return int64(le.Uint32(b[4:]))+8 <= int64(len(b))+1 // one byte can be padding
	case len(b) > 12 && string(b[4:8]) == "ftyp": // AVIF and the like
		for at := int64(0); at < int64(len(b)); {
			rest := int64(len(b)) - at
			if rest < 8 {
				return true // a few bytes too many
			}
			n := int64(be.Uint32(b[at:]))
			if n == 1 && rest >= 16 {
				n = int64(be.Uint64(b[at+8:]))
			}
			if n == 0 { // up to the end
				return true
			}
			if n < 8 || n > rest {
				return false
			}
			at += n
		}
		return true
	case strings.HasPrefix(kind, "text/"): // a web page that says "not found"
		return false
	}
	return len(bytes.TrimLeft(b[:min(len(b), 4096)], "\x00")) > 0
}

var hole = make([]byte, 4096)

// wholeJPEG draws a JPEG only when its end mark is missing, or when there is a
// hole in it, as in a download that was never finished.
func wholeJPEG(b []byte) bool {
	end := bytes.LastIndex(b, []byte{0xff, 0xd9})
	if end > 0 && len(bytes.TrimRight(b[end+2:], "\x00")) < 1024 && !bytes.Contains(b[:end], hole) {
		return true
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		// Go's decoder doesn't know every kind; what it can't read may be fine.
		var other jpeg.UnsupportedError
		return errors.As(err, &other)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxCheckedPixels {
		return true
	}
	// Without the mark at the end a picture still shows, so give it one.
	_, err = jpeg.Decode(io.MultiReader(bytes.NewReader(b), bytes.NewReader([]byte{0xff, 0xd9})))
	var other jpeg.UnsupportedError
	return err == nil || errors.As(err, &other)
}

const maxCheckedPixels = 100_000_000

// Same returns what two checks of a comic agree on. A share can hand over
// something wrong once.
func (c PageCheck) Same(d PageCheck) PageCheck {
	if len(d.Damaged) < len(c.Damaged) {
		c, d = d, c
	}
	return PageCheck{Pages: c.Pages, Cut: c.Cut && d.Cut,
		Damaged: slices.DeleteFunc(slices.Clone(c.Damaged), func(p int) bool { return !slices.Contains(d.Damaged, p) })}
}

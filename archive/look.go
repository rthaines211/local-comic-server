package archive

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/nwaples/rardecode/v2"
)

// Contents counts what is in an archive.
type Contents struct {
	Pages  int
	Others int // files a comic has no use for
}

// besidesPages are what comics come with, and pictures LCS can't show. They say
// nothing of what an archive is.
var besidesPages = map[string]bool{
	".xml": true, ".txt": true, ".nfo": true, ".sfv": true, ".md5": true, ".url": true, ".db": true, ".ini": true,
	".json": true, ".acbf": true, ".jxl": true, ".jp2": true, ".tif": true, ".tiff": true, ".bmp": true, ".heic": true,
}

// ListContents counts the pages and other files in the zip, RAR, 7z or tar at
// path, by their names. It unpacks nothing.
func ListContents(path string) (c Contents, err error) {
	add := func(name string) {
		switch base := strings.ToLower(filepath.Base(strings.ReplaceAll(name, `\`, "/"))); {
		case isMacJunk(name) || strings.HasPrefix(base, "."):
		case isImageName(name):
			c.Pages++
		case !besidesPages[filepath.Ext(base)]:
			c.Others++
		}
	}
	switch formatOf(path) {
	case isZip:
		zr, err := zip.OpenReader(path)
		if err != nil {
			return c, err
		}
		defer zr.Close()
		for _, f := range zr.File {
			if !strings.HasSuffix(f.Name, "/") {
				add(f.Name)
			}
		}
	case isRAR4, isRAR5:
		defer func() { // a damaged one
			if p := recover(); p != nil {
				err = fmt.Errorf("damaged RAR: %v", p)
			}
		}()
		files, err := rardecode.List(path, rardecode.MaxDictionarySize(maxRARDictionary))
		if err != nil {
			return c, err
		}
		for _, f := range files {
			if !f.IsDir {
				add(f.Name)
			}
		}
	case is7z, isTar:
		return c, walkCBR(path, func(name string, _ func(io.Writer) error) error {
			if !strings.HasSuffix(name, "/") {
				add(name)
			}
			return nil
		})
	default:
		return c, errors.New("not an archive")
	}
	return c, nil
}

// LooksLikeComic reports whether an archive with nothing in its name to say so
// holds the pages of a comic: next to no other files.
func (c Contents) LooksLikeComic() bool { return c.Pages > 0 && c.Others*4 <= c.Pages }

var rarPartRe = regexp.MustCompile(`(?i)\.part\d+\.rar$`)

// IsRARPart reports whether a file name is that of a piece of a RAR that was cut
// up, which can't be read.
func IsRARPart(name string) bool { return rarPartRe.MatchString(name) }

// A PDF can be a comic, or a bill, a manual or a novel. A comic's page is a
// picture, or drawn; a document's is text with little around it.
const (
	pdfLooks       = 9    // pages looked at, spread over the PDF
	pdfPlainText   = 1500 // characters: more than fit in a comic's balloons
	pdfSomeText    = 100
	pdfDrawing     = 1000 // lines and curves: more than a bill's boxes
	pdfMostObjects = 3000 // looked at in a page
	pdfLookTime    = 10 * time.Second
)

// IsDocument reports whether the PDF at path is clearly a document and no comic.
// When it isn't clear it is no document.
func IsDocument(path string) (bool, error) {
	if !pdfJITAllowed() {
		return false, ErrSlow // it would take minutes
	}
	text, art := 0, 0
	document := false
	err := withPDF(path, pdfRenderTimeout, func(p pdfium.Pdfium, doc references.FPDF_DOCUMENT) error {
		n, err := p.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrPDF, err)
		}
		start := time.Now()
		looks := min(pdfLooks, n.PageCount)
		for i := range looks {
			if time.Since(start) > pdfLookTime {
				return nil
			}
			at := (2*i + 1) * n.PageCount / (2 * looks)
			isText, isArt, err := lookAtPage(p, doc, at)
			if err != nil {
				return nil // a damaged page: leave it to the reader
			}
			if isText {
				text++
			} else if isArt {
				art++
			}
			if art*4 > looks {
				return nil
			}
		}
		document = text*2 >= looks && art*3 <= text && text > 0
		return nil
	})
	return document, err
}

func lookAtPage(p pdfium.Pdfium, doc references.FPDF_DOCUMENT, index int) (isText, isArt bool, err error) {
	loaded, err := p.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: doc, Index: index})
	if err != nil {
		return false, false, err
	}
	defer p.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: loaded.Page})
	page := requests.Page{ByReference: &loaded.Page}
	size, err := p.FPDF_GetPageSizeByIndex(&requests.FPDF_GetPageSizeByIndex{Document: doc, Index: index})
	if err != nil {
		return false, false, err
	}
	chars := 0
	if t, err := p.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: page}); err == nil {
		if c, err := p.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: t.TextPage}); err == nil {
			chars = c.Count
		}
		p.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: t.TextPage})
	}
	count, err := p.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: page})
	if err != nil {
		return false, false, err
	}

	s := pdfPageSurvey{p: p, w: size.Width, h: size.Height, left: pdfMostObjects}
	for i := 0; i < count.Count && s.left > 0; i++ {
		o, err := p.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: page, Index: i})
		if err != nil {
			return false, false, err
		}
		s.add(o.PageObject, 0)
	}
	if s.pictures >= 0.5 {
		return false, true, nil
	}
	if chars >= pdfPlainText {
		return true, false, nil
	}
	if s.drawing >= pdfDrawing || s.left <= 0 {
		return false, true, nil
	}
	return chars >= pdfSomeText, false, nil
}

// pdfPageSurvey adds up what is on a page.
type pdfPageSurvey struct {
	p        pdfium.Pdfium
	w, h     float64
	pictures float64 // the part of the page they cover
	drawing  int     // lines and curves
	left     int     // objects still looked at
}

func (s *pdfPageSurvey) add(o references.FPDF_PAGEOBJECT, depth int) {
	s.left--
	kind, err := s.p.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: o})
	if err != nil {
		return
	}
	switch kind.Type {
	case enums.FPDF_PAGEOBJ_IMAGE, enums.FPDF_PAGEOBJ_SHADING:
		// Inside a form it's in the form's own measure, which is the page's as a rule.
		if b, err := s.p.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: o}); err == nil && s.w > 0 && s.h > 0 {
			s.pictures += min(float64(b.Right-b.Left), s.w) * min(float64(b.Top-b.Bottom), s.h) / (s.w * s.h)
		}
	case enums.FPDF_PAGEOBJ_PATH:
		if n, err := s.p.FPDFPath_CountSegments(&requests.FPDFPath_CountSegments{PageObject: o}); err == nil {
			s.drawing += n.Count
		}
	case enums.FPDF_PAGEOBJ_FORM:
		n, err := s.p.FPDFFormObj_CountObjects(&requests.FPDFFormObj_CountObjects{PageObject: o})
		if err != nil || depth > 8 {
			return
		}
		for i := 0; i < n.Count && s.left > 0; i++ {
			if in, err := s.p.FPDFFormObj_GetObject(&requests.FPDFFormObj_GetObject{PageObject: o, Index: uint64(i)}); err == nil {
				s.add(in.PageObject, depth+1)
			}
		}
	}
}

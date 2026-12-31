package archive

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"log"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"

	"github.com/rthaines211/gutter-server/metadata"
)

// A PDF's bookmarks and an ePUB's contents are read for the chapters of the
// comic. A comic opens without them when they can't be read.

const (
	maxOutline      = 2000 // lines read
	maxOutlineDepth = 8
	outlineTime     = 5 * time.Second
)

// Outline is the table of contents in the comic itself, nil when its kind of
// file has none.
func Outline(r Reader) []metadata.OutlineItem {
	if o, ok := r.(interface{ outline() []metadata.OutlineItem }); ok {
		return o.outline()
	}
	return nil
}

// outline reads the PDF's bookmarks. It isn't part of opening the PDF, which a
// scan does for every one.
func (r *PDFReader) outline() []metadata.OutlineItem {
	var out []metadata.OutlineItem
	err := withPDF(r.path, pdfOpenTimeout, func(p pdfium.Pdfium, doc references.FPDF_DOCUMENT) error {
		out = pdfOutline(p, doc)
		return nil
	})
	if err != nil {
		log.Printf("pdf: bookmarks of %s: %v", filepath.Base(r.path), err)
		return nil // out may still be written to
	}
	return out
}

func pdfOutline(p pdfium.Pdfium, doc references.FPDF_DOCUMENT) (out []metadata.OutlineItem) {
	until := time.Now().Add(outlineTime)
	// A damaged PDF can have bookmarks that go round in a circle: the count ends it.
	var under func(parent *references.FPDF_BOOKMARK, depth int)
	under = func(parent *references.FPDF_BOOKMARK, depth int) {
		if depth >= maxOutlineDepth {
			return
		}
		first, err := p.FPDFBookmark_GetFirstChild(&requests.FPDFBookmark_GetFirstChild{Document: doc, Bookmark: parent})
		if err != nil {
			return
		}
		for b := first.Bookmark; b != nil && len(out) < maxOutline && time.Now().Before(until); {
			it := metadata.OutlineItem{Page: pdfBookmarkPage(p, doc, *b), Depth: depth}
			if t, err := p.FPDFBookmark_GetTitle(&requests.FPDFBookmark_GetTitle{Bookmark: *b}); err == nil {
				it.Title = t.Title
			}
			out = append(out, it)
			under(b, depth+1)
			next, err := p.FPDFBookmark_GetNextSibling(&requests.FPDFBookmark_GetNextSibling{Document: doc, Bookmark: *b})
			if err != nil {
				return
			}
			b = next.Bookmark
		}
	}
	under(nil, 0)
	return out
}

// pdfBookmarkPage is the page a bookmark leads to, -1 for none.
func pdfBookmarkPage(p pdfium.Pdfium, doc references.FPDF_DOCUMENT, b references.FPDF_BOOKMARK) int {
	var dest *references.FPDF_DEST
	if d, err := p.FPDFBookmark_GetDest(&requests.FPDFBookmark_GetDest{Document: doc, Bookmark: b}); err == nil {
		dest = d.Dest
	}
	if dest == nil {
		a, err := p.FPDFBookmark_GetAction(&requests.FPDFBookmark_GetAction{Bookmark: b})
		if err != nil || a.Action == nil {
			return -1
		}
		d, err := p.FPDFAction_GetDest(&requests.FPDFAction_GetDest{Document: doc, Action: *a.Action})
		if err != nil || d.Dest == nil {
			return -1
		}
		dest = d.Dest
	}
	at, err := p.FPDFDest_GetDestPageIndex(&requests.FPDFDest_GetDestPageIndex{Document: doc, Dest: *dest})
	if err != nil {
		return -1
	}
	return at.Index
}

func (r *EPUBReader) outline() []metadata.OutlineItem { return r.contents }

// contents reads the book's table of contents: the "nav" page of an ePUB 3,
// else the NCX of an ePUB 2. Many books have both, and one can be a stub.
func (b *epubBook) contents() []metadata.OutlineItem {
	var nav, ncx []metadata.OutlineItem
	for _, it := range b.pkg.Items {
		if nav == nil && strings.Contains(" "+it.Properties+" ", " nav ") {
			nav = b.navContents(b.find(b.base, it.Href))
		}
	}
	if len(metadata.OutlineChapters(nav, len(b.pages))) > 0 {
		return nav
	}
	toc := b.find(b.base, b.byID[b.pkg.Spine.Toc].Href)
	for _, it := range b.pkg.Items {
		if toc == nil && (it.Type == "application/x-dtbncx+xml" || strings.EqualFold(path.Ext(it.Href), ".ncx")) {
			toc = b.find(b.base, it.Href)
		}
	}
	if ncx = b.ncxContents(toc); len(ncx) > 0 {
		return ncx
	}
	return nav
}

// leadsTo is the page of the comic that a link in folder dir leads to, -1 for
// none. A page of text was left out of the comic: what comes after it is meant.
func (b *epubBook) leadsTo(dir, href string) int {
	f := b.find(dir, href)
	if f == nil {
		return -1
	}
	if i, ok := b.starts[f]; ok && i < len(b.pages) {
		return i
	}
	return -1
}

func markupDir(f *zip.File) string { return path.Dir(strings.ReplaceAll(f.Name, `\`, "/")) }

func (b *epubBook) ncxContents(f *zip.File) (out []metadata.OutlineItem) {
	if f == nil {
		return nil
	}
	data, err := b.markup(f)
	if err != nil {
		return nil
	}
	type point struct {
		Label string `xml:"navLabel>text"`
		To    struct {
			Src string `xml:"src,attr"`
		} `xml:"content"`
		Points []point `xml:"navPoint"`
	}
	var ncx struct {
		Points []point `xml:"navMap>navPoint"`
	}
	if err := decodeXML(data, &ncx); err != nil {
		return nil
	}
	var add func(ps []point, depth int)
	add = func(ps []point, depth int) {
		for _, p := range ps {
			if len(out) >= maxOutline || depth >= maxOutlineDepth {
				return
			}
			out = append(out, metadata.OutlineItem{Title: p.Label, Page: b.leadsTo(markupDir(f), p.To.Src), Depth: depth})
			add(p.Points, depth+1)
		}
	}
	add(ncx.Points, 0)
	return out
}

// navContents reads <nav epub:type="toc"><ol><li><a href="…">Title</a><ol>…
// The nav page can also list every page and the landmarks, in a nav of their own.
func (b *epubBook) navContents(f *zip.File) (out []metadata.OutlineItem) {
	if f == nil {
		return nil
	}
	data, err := b.markup(f)
	if err != nil {
		return nil
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	d.AutoClose, d.Entity = xml.HTMLAutoClose, xml.HTMLEntity
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	attr := func(t xml.StartElement, name string) string {
		for _, a := range t.Attr {
			if strings.EqualFold(a.Name.Local, name) {
				return a.Value
			}
		}
		return ""
	}
	inside, lists := false, 0
	var text *strings.Builder // of the link or heading being read
	page := -1
	for len(out) < maxOutline {
		tok, err := d.Token()
		if err != nil {
			if !errors.Is(err, io.EOF) && len(out) == 0 {
				return nil
			}
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			switch {
			case name == "nav":
				kinds := strings.Fields(attr(t, "type") + " " + strings.TrimPrefix(attr(t, "role"), "doc-"))
				for _, k := range kinds {
					inside = inside || k == "toc"
				}
			case !inside:
			case name == "ol" || name == "ul":
				lists++
			case (name == "a" || name == "span") && text == nil && lists > 0:
				text, page = &strings.Builder{}, -1
				if name == "a" {
					page = b.leadsTo(markupDir(f), attr(t, "href"))
				}
			case name == "a" && text != nil: // <span><a>
				page = b.leadsTo(markupDir(f), attr(t, "href"))
			}
		case xml.CharData:
			if text != nil {
				text.Write(t)
			}
		case xml.EndElement:
			switch name := strings.ToLower(t.Name.Local); {
			case !inside:
			case name == "nav":
				return out
			case name == "ol" || name == "ul":
				lists--
			case name == "li":
				text = nil
			case (name == "a" || name == "span") && text != nil:
				if s := strings.TrimSpace(text.String()); s != "" && lists <= maxOutlineDepth {
					out = append(out, metadata.OutlineItem{Title: s, Page: page, Depth: lists - 1})
				}
				text = nil
			}
		}
	}
	return out
}

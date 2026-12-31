package archive

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/internal/testpdf"
	"github.com/rthaines211/gutter-server/metadata"
)

type items = []metadata.OutlineItem

func outlineOf(t *testing.T, path string) items {
	t.Helper()
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	return Outline(r)
}

// pdfWith writes a PDF of six pages whose catalog also has extra, and whose
// objects from 9 on are objs. Pages are objects 3 to 8.
func pdfWith(t *testing.T, extra string, objs ...string) string {
	all := []string{"<< /Type /Catalog /Pages 2 0 R " + extra + " >>", "<< /Type /Pages /Count 6 /Kids [3 0 R 4 0 R 5 0 R 6 0 R 7 0 R 8 0 R] >>"}
	for range 6 {
		all = append(all, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 40 60] /Resources << >> >>")
	}
	path := filepath.Join(t.TempDir(), "x.pdf")
	testpdf.WriteObjects(t, path, append(all, objs...)...)
	return path
}

func TestPDFBookmarks(t *testing.T) {
	usePageCache(t)
	path := pdfWith(t, "/Outlines 9 0 R /Dests << /ch3 [7 0 R /Fit] >>",
		"<< /Type /Outlines /First 10 0 R /Last 13 0 R >>",
		"<< /Title (Volume 1) /Parent 9 0 R /Next 13 0 R /First 11 0 R /Last 12 0 R /Dest [3 0 R /Fit] >>",
		"<< /Title (Chapter 1) /Parent 10 0 R /Next 12 0 R /Dest [3 0 R /Fit] >>",
		"<< /Title <FEFF005A006F00EB0020D83DDE00> /Parent 10 0 R /A << /S /GoTo /D [5 0 R /Fit] >> >>",
		"<< /Title (Chapter 3) /Parent 9 0 R /Next 14 0 R /Dest /ch3 >>",
		"<< /Title (On the web) /Parent 9 0 R /A << /S /URI /URI (https://example.com) >> >>")
	got := outlineOf(t, path)
	want := items{{Title: "Volume 1", Page: 0}, {Title: "Chapter 1", Page: 0, Depth: 1}, {Title: "Zoë 😀", Page: 2, Depth: 1},
		{Title: "Chapter 3", Page: 4}, {Title: "On the web", Page: -1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got := outlineOf(t, pdfWith(t, "")); got != nil {
		t.Errorf("no bookmarks: %+v", got)
	}
}

// Damaged bookmarks neither hang nor close the comic.
func TestPDFBookmarksThatGoRound(t *testing.T) {
	usePageCache(t)
	for name, objs := range map[string][]string{
		"next is itself":  {"<< /First 10 0 R >>", "<< /Title (A) /Next 10 0 R /Dest [3 0 R /Fit] >>"},
		"child is itself": {"<< /First 10 0 R >>", "<< /Title (A) /First 10 0 R /Next 11 0 R /Dest [3 0 R /Fit] >>", "<< /Title (B) /First 10 0 R /Next 10 0 R >>"},
		"nothing there":   {"<< /First 99 0 R >>"},
		"not a list":      {"(hello)"},
	} {
		path := pdfWith(t, "/Outlines 9 0 R", objs...)
		if n := len(outlineOf(t, path)); n > maxOutline {
			t.Errorf("%s: %d lines", name, n)
		}
		r, err := Open(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		pageImage(t, r, 5)
	}
}

const (
	navHead = `<?xml version="1.0"?><!DOCTYPE html><html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><meta charset="utf-8"><title>x</title></head><body>
<nav epub:type="page-list"><ol><li><a href="p/2.xhtml">1</a></li></ol></nav>`
	navEnd = `<nav epub:type="landmarks"><ol><li><a href="p/1.xhtml">Start</a></li></ol></nav></body></html>`
)

// tocEPUB has seven web pages of a picture each, but number 3, which is text.
func tocEPUB(t *testing.T, manifest, spine string, files ...[2]string) string {
	opf := "<package><manifest>" + manifest
	refs := ""
	all := [][2]string{}
	for i := 1; i <= 7; i++ {
		opf += fmt.Sprintf(`<item id="p%d" href="p/%d.xhtml"/>`, i, i)
		refs += fmt.Sprintf(`<itemref idref="p%d"/>`, i)
		page := fmt.Sprintf(`<html><img src="../i/%d.jpg"/></html>`, i)
		if i == 3 {
			page = "<html>" + strings.Repeat("words ", 40) + "</html>"
		}
		all = append(all, [2]string{fmt.Sprintf("o/p/%d.xhtml", i), page}, [2]string{fmt.Sprintf("o/i/%d.jpg", i), "x"})
	}
	all = append(all, [2]string{"o/o.opf", opf + "</manifest><spine " + spine + ">" + refs + "</spine></package>"})
	return writeEPUB(t, append(all, files...)...)
}

func TestEPUBContents(t *testing.T) {
	nav := `<item id="nav" href="nav.xhtml" properties="scripted nav"/>`
	ncx := `<item id="n" href="toc.ncx" media-type="application/x-dtbncx+xml"/>`
	ncxFile := [2]string{"o/toc.ncx", `<?xml version="1.0"?><ncx xmlns="http://www.daisy.org/z3986/2005/ncx/"><navMap>
<navPoint id="a"><navLabel><text>Volume 1</text></navLabel><content src="p/1.xhtml"/>
 <navPoint id="b"><navLabel><text>Ch. &amp; 1</text></navLabel><content src="p/2.xhtml#top"/></navPoint></navPoint>
<navPoint id="c"><navLabel><text>Volume 2</text></navLabel><content src="p%2F6.xhtml"/></navPoint></navMap></ncx>`}
	fromNCX := items{{Title: "Volume 1", Page: 0}, {Title: "Ch. & 1", Page: 1, Depth: 1}, {Title: "Volume 2", Page: 4}}

	got := outlineOf(t, tocEPUB(t, nav, "", [2]string{"o/nav.xhtml", navHead + `<nav epub:type="toc"><h1>Contents</h1><ol>
<li><a href="p/1.xhtml">Cover</a></li>
<li><span>Part one</span><ol><li><a href="p/3.xhtml"><b>Chapter</b> 1<br></a></li><li><a href="p/5.xhtml#x">Chapter&nbsp;2</a></li></ol></li>
<li><a href="gone.xhtml">Lost</a></li></ol></nav>` + navEnd}))
	want := items{{Title: "Cover", Page: 0}, {Title: "Part one", Page: -1}, {Title: "Chapter 1", Page: 2, Depth: 1},
		{Title: "Chapter\u00a02", Page: 3, Depth: 1}, {Title: "Lost", Page: -1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("nav: got  %+v\nwant %+v", got, want)
	}

	if got := outlineOf(t, tocEPUB(t, ncx, `toc="n"`, ncxFile)); !reflect.DeepEqual(got, fromNCX) {
		t.Errorf("ncx: %+v", got)
	}
	// A nav page of one line and a whole NCX beside it.
	stub := [2]string{"o/nav.xhtml", navHead + `<nav epub:type="toc"><ol><li><a href="p/1.xhtml">Saga</a></li></ol></nav>` + navEnd}
	if got := outlineOf(t, tocEPUB(t, nav+ncx, "", stub, ncxFile)); !reflect.DeepEqual(got, fromNCX) {
		t.Errorf("stub nav: %+v", got)
	}
	for _, broken := range []string{"", "<html", strings.Repeat("<ol>", 5000), navHead + `<nav epub:type="toc"><ol><li><a href="p/1.xhtml">` + strings.Repeat("<ol><li>", 3000)} {
		if got := outlineOf(t, tocEPUB(t, nav, "", [2]string{"o/nav.xhtml", broken}, [2]string{"o/toc.ncx", broken})); len(got) > 1 {
			t.Errorf("broken: %+v", got)
		}
	}
}

// A cover put before the first page moves every chapter one page on.
func TestEPUBContentsAfterACover(t *testing.T) {
	r, err := OpenEPUB("testdata/epub/cover_apart.epub")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	zr, _ := openWholeZip("testdata/epub/cover_apart.epub")
	defer zr.Close()
	b, err := readEPUB(zr.Reader)
	if err != nil {
		t.Fatal(err)
	}
	before := map[int]int{}
	for _, i := range b.starts {
		before[i]++
	}
	if err := b.addCover(); err != nil {
		t.Fatal(err)
	}
	if len(b.pages) != r.PageCount() || before[0] == 0 {
		t.Fatal("not the book this test needs")
	}
	for f, i := range b.starts {
		if i == 0 {
			t.Errorf("%s still starts at the cover", f.Name)
		}
	}
}

// Package testpdf writes small PDFs for tests.
package testpdf

import (
	"bytes"
	"fmt"
	"os"
	"testing"
)

// Page is a page of W x H points filled with one color (0-1 RGB). Ops, if
// set, are extra drawing operators.
type Page struct {
	W, H    float64
	R, G, B float64
	Ops     string
}

// Write writes a PDF with these pages to path.
func Write(t testing.TB, path string, pages ...Page) {
	t.Helper()
	kids := ""
	for i := range pages {
		kids += fmt.Sprintf("%d 0 R ", 3+2*i)
	}
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(pages), kids)}
	for i, p := range pages {
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %g %g] /Contents %d 0 R /Resources << >> >>", p.W, p.H, 4+2*i),
			Stream("", fmt.Sprintf("%g %g %g rg 0 0 %g %g re f\n%s", p.R, p.G, p.B, p.W, p.H, p.Ops)))
	}
	WriteObjects(t, path, objs...)
}

// WriteText writes a PDF of pages with this many lines of text each, such as a
// bill or a manual has.
func WriteText(t testing.TB, path string, pages, lines int) {
	t.Helper()
	text := "BT /F1 10 Tf 12 TL 50 740 Td\n"
	for range lines {
		text += "(Please pay the amount below before the end of the month.) Tj T*\n"
	}
	kids := ""
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>", Stream("", text+"ET")}
	for i := range pages {
		kids += fmt.Sprintf("%d 0 R ", 5+i)
		objs = append(objs, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 3 0 R >> >> >>")
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", pages, kids)
	WriteObjects(t, path, objs...)
}

// Stream is a stream object's body; dict holds extra dictionary entries.
func Stream(dict, data string) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}

// WriteObjects writes a PDF of these objects, numbered from 1; the first is
// the catalog.
func WriteObjects(t testing.TB, path string, objs ...string) {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	xref := fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for i, o := range objs {
		xref += fmt.Sprintf("%010d 00000 n \n", b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	at := b.Len()
	fmt.Fprintf(&b, "%strailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref, len(objs)+1, at)
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

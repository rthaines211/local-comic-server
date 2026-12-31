package archive

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/internal/testpdf"
)

func TestListContents(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, files ...string) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		zw := zip.NewWriter(f)
		for _, n := range files {
			if _, err := zw.Create(n); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}
	rar := filepath.Join(dir, "old.rar")
	if err := os.WriteFile(rar, rar4([2]string{"p/01.jpg", "a"}, [2]string{"p/02.jpg", "b"}, [2]string{"read me.txt", "c"}), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path  string
		want  Contents
		comic bool
	}{
		{write("comic.zip", "Saga/", "Saga/01.jpg", "Saga/02.PNG", "ComicInfo.xml", "scan.nfo", "__MACOSX/Saga/._01.jpg", "Saga/.DS_Store", "Saga/Thumbs.db"), Contents{2, 0}, true},
		{write("papers.zip", "bill.pdf", "letter.docx", "scan.jpg"), Contents{1, 2}, false},
		{write("comics.zip", "Saga 001.cbz", "Saga 002.cbz", "cover.jpg"), Contents{1, 2}, false},
		{write("website.zip", "index.html", "a.css", "1.png", "2.png", "3.png", "4.png"), Contents{4, 2}, false},
		{write("one stray.zip", "1.png", "2.png", "3.png", "4.png", "font.ttf"), Contents{4, 1}, true},
		{write("empty.zip"), Contents{}, false},
		{rar, Contents{2, 0}, true},
		{"testdata/rar5.cbr", Contents{4, 0}, true},
		{"testdata/copy.cb7", Contents{3, 0}, true},
		{"testdata/ustar.cbt", Contents{3, 0}, true},
	} {
		got, err := ListContents(c.path)
		if err != nil || got != c.want || got.LooksLikeComic() != c.comic {
			t.Errorf("%s: %+v, %v, comic %v", c.path, got, err, got.LooksLikeComic())
		}
	}
	broken := filepath.Join(dir, "broken.zip")
	os.WriteFile(broken, []byte("PK\x03\x04 and then nothing"), 0o644)
	cut, _ := os.ReadFile("testdata/rar5.cbr")
	os.WriteFile(filepath.Join(dir, "cut.rar"), cut[:len(cut)/2], 0o644)
	for _, p := range []string{broken, filepath.Join(dir, "cut.rar"), filepath.Join(dir, "none.zip")} {
		if c, err := ListContents(p); err == nil {
			t.Errorf("%s: %+v", p, c)
		}
	}
}

func TestIsRARPart(t *testing.T) {
	for name, want := range map[string]bool{"Saga.part1.rar": true, "Saga.PART02.RAR": true, "Saga part 1.rar": false, "Saga.part1.cbr": false, "Saga.rar": false} {
		if IsRARPart(name) != want {
			t.Error(name)
		}
	}
}

func TestIsDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.pdf")
	check := func(what string, want bool) {
		t.Helper()
		if got, err := IsDocument(path); err != nil || got != want {
			t.Errorf("%s: document %v, %v", what, got, err)
		}
	}
	testpdf.WriteText(t, path, 1, 6)
	check("a bill", true)
	testpdf.WriteText(t, path, 40, 50)
	check("a manual", true)
	testpdf.WriteText(t, path, 3, 1)
	check("a line a page", false)

	page := testpdf.Page{W: 600, H: 900, R: 1}
	testpdf.Write(t, path, page, page)
	check("nothing but color", false)
	var drawn strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&drawn, "%d %d m %d %d l S\n", i%600, i%900, (i*7)%600, (i*11)%900)
	}
	page.Ops = drawn.String()
	testpdf.Write(t, path, page, page)
	check("drawn pages", false)

	// Scans, also with the words they hold under them.
	image := testpdf.Stream("/Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8", "x")
	words := "BT /F1 6 Tf 8 TL 3 Tr 20 880 Td\n" + strings.Repeat("(what a scanner read on the page, line by line) Tj T*\n", 60) + "ET\n"
	for what, content := range map[string]string{
		"a scan":            "q 600 0 0 900 0 0 cm /I Do Q",
		"a scan with words": "q 600 0 0 900 0 0 cm /I Do Q " + words,
	} {
		testpdf.WriteObjects(t, path, "<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 900] /Contents 4 0 R /Resources << /XObject << /I 5 0 R >> /Font << /F1 6 0 R >> >> >>",
			testpdf.Stream("", content), image, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
		check(what, false)
	}

	os.WriteFile(path, []byte("%PDF-1.4 broken"), 0o644)
	if doc, err := IsDocument(path); doc || err == nil {
		t.Errorf("a broken one: %v, %v", doc, err)
	}
	if doc, err := IsDocument("testdata/locked.pdf"); doc || err == nil {
		t.Errorf("a locked one: %v, %v", doc, err)
	}
}

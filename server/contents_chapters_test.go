package server

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/cache"
	"github.com/rthaines211/gutter-server/internal/testpdf"
	"github.com/rthaines211/gutter-server/metadata"
)

func TestBookmarksAndContentsAreChapters(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{ComicDirs: []string{dir}, CoverDir: t.TempDir(), Cache: cache.NewLRU(10)}
	want := func(name string, chapters ...metadata.Chapter) {
		t.Helper()
		info, err := srv.readComicInfo(pathToID(name))
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(info.Chapters) != fmt.Sprint(chapters) {
			t.Errorf("%s: %v, want %v", name, info.Chapters, chapters)
		}
		found := srv.detectCandidates(pathToID(name), nil)
		if len(found) != len(chapters) || found[0].Title != chapters[0].Title {
			t.Errorf("%s: candidates %+v", name, found)
		}
	}

	testpdf.WriteObjects(t, filepath.Join(dir, "a.pdf"),
		"<< /Type /Catalog /Pages 2 0 R /Outlines 7 0 R >>", "<< /Type /Pages /Count 4 /Kids [3 0 R 4 0 R 5 0 R 6 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 40 60] >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 40 60] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 40 60] >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 40 60] >>",
		"<< /First 8 0 R >>", "<< /Title (One) /Next 9 0 R /Dest [3 0 R /Fit] >>", "<< /Title (Two) /Dest [5 0 R /Fit] >>")
	want("a.pdf", metadata.Chapter{Page: 0, Title: "One"}, metadata.Chapter{Page: 2, Title: "Two"})

	epub := func(name string, more ...[2]string) {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		zw := zip.NewWriter(f)
		defer zw.Close()
		opf, spine := `<package><manifest><item id="nav" href="nav.xhtml" properties="nav"/>`, ""
		for i := range 4 {
			opf += fmt.Sprintf(`<item id="p%d" href="%d.xhtml"/>`, i, i)
			spine += fmt.Sprintf(`<itemref idref="p%d"/>`, i)
			more = append(more, [2]string{fmt.Sprintf("%d.xhtml", i), fmt.Sprintf(`<img src="%d.png"/>`, i)}, [2]string{fmt.Sprintf("%d.png", i), string(pngBytes(t, 6, 9))})
		}
		more = append(more, [2]string{"b.opf", opf + "</manifest><spine>" + spine + "</spine></package>"},
			[2]string{"nav.xhtml", `<html><nav epub:type="toc"><ol><li><a href="1.xhtml">Uno</a></li><li><a href="3.xhtml">Dos</a></li></ol></nav></html>`})
		for _, e := range more {
			w, _ := zw.Create(e[0])
			w.Write([]byte(e[1]))
		}
	}
	epub("b.epub")
	want("b.epub", metadata.Chapter{Page: 1, Title: "Uno"}, metadata.Chapter{Page: 3, Title: "Dos"})
	epub("c.epub", [2]string{"ComicInfo.xml", `<ComicInfo><Pages><Page Image="2" Bookmark="Mine"/></Pages></ComicInfo>`})
	want("c.epub", metadata.Chapter{Page: 2, Title: "Mine"})
}

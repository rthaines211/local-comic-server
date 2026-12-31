package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/internal/testpdf"
	"github.com/rthaines211/gutter-server/store"
)

func why(t *testing.T, srv *Server, path string) (n notListed) {
	t.Helper()
	w := get(srv.NewRouter(), "/library/why?path="+url.QueryEscape(path))
	if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil || w.Code != 200 {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	if n.Text == "" {
		t.Errorf("%s: no text", path)
	}
	return n
}

func addZip(t *testing.T, path string, names ...string) {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, n := range names {
		w, _ := zw.Create(n)
		w.Write([]byte(n))
	}
	zw.Close()
	putText(t, path, b.String())
}

func putText(t *testing.T, path, data string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWhyNotListed(t *testing.T) {
	srv, root, second, elsewhere := newTestServer(t), t.TempDir(), t.TempDir(), t.TempDir()
	at := func(rel string) string { return filepath.Join(root, rel) }
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Saga 002.cbz", "b")
	copyFixture(t, "test.cbz", at("Saga/Saga 003.cbz"))
	copyFixture(t, "locked.pdf", at("Saga/Saga 003.pdf"))
	putText(t, at("Saga/Saga 004.cbz"), "<html>404</html>")
	putText(t, at("Saga/Saga 005.7z"), "7z")
	addZip(t, at("Saga/taxes.zip"), "2023.pdf", "2024.pdf")
	addZip(t, at("Saga/Saga 012.zip"), "1.jpg", "2.jpg")
	addZip(t, at("Saga/Saga 013.cbr"), "1.jpg", "2.jpg")
	addZip(t, at("Saga/Saga 013.cbz"), "1.jpg", "2.jpg")
	putText(t, at("Saga/Saga 014.part1.rar"), "Rar!")
	testpdf.WriteText(t, at("Saga/bill.pdf"), 3, 30)
	putText(t, at("Saga/Saga 006.cbz.crdownload"), "PK")
	putText(t, at("Saga/cover.jpg"), "x")
	putText(t, at("Saga/notes.txt"), "x")
	putText(t, at("Saga/novel.mobi"), "x")
	putText(t, at("Saga/.Saga 007.cbz.icloud"), "x")
	putText(t, at("Saga/._Saga 001.cbz"), "x")
	addComic(t, root, ".old/Saga 008.cbz", "c")
	addComic(t, root, "#recycle/Saga 009.cbz", "d")
	// Rook: Exodus and Rook Exodus are one series, and both have a number 1.
	addComic(t, root, "Rook: Exodus (2024)/Rook Exodus 001.cbz", "e")
	addComic(t, root, "Rook: Exodus (2024)/Rook Exodus 002.cbz", "f")
	addComic(t, root, "Rook Exodus (2024)/Rook Exodus 001 (Digital).cbz", "g")
	// Another run of Batman, on the second disk.
	addComic(t, root, "Batman/Batman 001 (2011).cbz", "h")
	addComic(t, root, "Batman/Batman 002 (2011).cbz", "i")
	addComic(t, second, "Batman/Batman 001 (2016).cbz", "j")
	putText(t, filepath.Join(elsewhere, "Saga 010.cbz"), "x")
	mustScan(t, srv, root, second)
	addComic(t, root, "Saga/Saga 011.cbz", "k") // after the scan

	for path, code := range map[string]string{
		at("Saga/Saga 001.cbz"):                                whyListed,
		at("Saga/Saga 004.cbz"):                                archive.Damaged,
		at("Saga/Saga 003.pdf"):                                whyBetterCopy,
		at("Saga/Saga 005.7z"):                                 whyPacked,
		at("Saga/taxes.zip"):                                   whyNoComic,
		at("Saga/Saga 012.zip"):                                whyListed,
		at("Saga/Saga 013.cbr"):                                whyBetterCopy,
		at("Saga/Saga 014.part1.rar"):                          whyPiece,
		at("Saga/bill.pdf"):                                    whyDocument,
		at("Saga/Saga 006.cbz.crdownload"):                     whyUnfinished,
		at("Saga/cover.jpg"):                                   whyPicture,
		at("Saga/notes.txt"):                                   whyWrongKind,
		at("Saga/novel.mobi"):                                  whyEbook,
		at("Saga/.Saga 007.cbz.icloud"):                        whyInCloud,
		at("Saga/._Saga 001.cbz"):                              whyHidden,
		at("Saga/Saga 011.cbz"):                                whyNotScanned,
		at("Saga/Saga 099.cbz"):                                missing,
		at(".old/Saga 008.cbz"):                                whyHidden,
		at("#recycle/Saga 009.cbz"):                            whyBin,
		at("Rook Exodus (2024)/Rook Exodus 001 (Digital).cbz"): whySameIssue,
		filepath.Join(second, "Batman/Batman 001 (2016).cbz"):  whyOtherRun,
		filepath.Join(elsewhere, "Saga 010.cbz"):               whyOutside,
		filepath.Join(elsewhere, "never.cbz"):                  whyOutside, // doesn't say whether it exists
		at("Saga"):                                             whyListed,
	} {
		got := why(t, srv, path)
		if got.Code != code || got.Listed != (code == whyListed || code == archive.Damaged) {
			t.Errorf("%s: %+v, want %s", path, got, code)
		}
	}
	if n := why(t, srv, at("Saga/Saga 001.cbz")); n.SeriesID != "saga" || n.Series != "Saga" {
		t.Errorf("%+v", n)
	}
	if n := why(t, srv, at("Rook Exodus (2024)/Rook Exodus 001 (Digital).cbz")); n.Instead != at("Rook: Exodus (2024)/Rook Exodus 001.cbz") {
		t.Errorf("%+v", n)
	}

	// By way of a link to the library folder.
	link := filepath.Join(elsewhere, "comics")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if n := why(t, srv, filepath.Join(link, "Saga/Saga 001.cbz")); !n.Listed || n.Path != at("Saga/Saga 001.cbz") {
		t.Errorf("%+v", n)
	}

	if w := get(srv.NewRouter(), "/library/why?path=Saga"); w.Code != 400 {
		t.Errorf("a path that isn't whole: %d", w.Code)
	}

	// A copy that isn't in the way any more is forgotten.
	os.Remove(at("Rook: Exodus (2024)/Rook Exodus 001.cbz"))
	if n := why(t, srv, at("Rook Exodus (2024)/Rook Exodus 001 (Digital).cbz")); n.Code != whyNotScanned {
		t.Errorf("%+v", n)
	}
	mustScan(t, srv, root, second)
	if left, err := srv.Store.ListLeftOut(); err != nil || len(left) != 1 {
		t.Errorf("%v %v", left, err)
	}

	store.SetOfflineRoots([]string{second})
	t.Cleanup(func() { store.SetOfflineRoots(nil) })
	if n := why(t, srv, filepath.Join(second, "Batman/Batman 001 (2016).cbz")); n.Code != driveAway {
		t.Errorf("%+v", n)
	}
	// What was left out there is known again when it is back.
	mustScan(t, srv, root, second)
	store.SetOfflineRoots(nil)
	if n := why(t, srv, filepath.Join(second, "Batman/Batman 001 (2016).cbz")); n.Code != whyOtherRun {
		t.Errorf("%+v", n)
	}
}

func TestWhyAFolderHasNoComics(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	at := func(rel string) string { return filepath.Join(root, rel) }
	os.MkdirAll(at("Empty"), 0o755)
	putText(t, at("Pages/1/01.jpg"), "x")
	putText(t, at("Pages/1/02.jpg"), "x")
	putText(t, at("Pages/readme.txt"), "x")
	addZip(t, at("Zips/taxes.zip"), "2024.pdf")
	putText(t, at("Zips/Saga 001.jpg"), "x")
	putText(t, at("Rars/Saga 001.rar"), "x")
	putText(t, at("Sevens/Saga 001.7z"), "x")
	putText(t, at("Papers/tax.docx"), "x")
	putText(t, at("Books/a.mobi"), "x")
	putText(t, at("Cloud/.Saga 001.cbz.icloud"), "x")
	putText(t, at("Bin/#recycle/Saga 001.cbz"), "x")
	putText(t, at("Junk/.DS_Store"), "x")
	addComics(t, root, "Saga/Saga 001.cbz")
	mustScan(t, srv, root)
	addComics(t, root, "New/New 001.cbz")
	for rel, want := range map[string][2]string{
		"Empty":  {whyEmptyFolder, "empty"},
		"Junk":   {whyEmptyFolder, "empty"},
		"Pages":  {whyPicture, "loose pictures"},
		"Zips":   {whyNoComic, "taxes.zip"},
		"Rars":   {archive.Damaged, "can't be read"},
		"Sevens": {whyPacked, "end in .cb7"},
		"Papers": {whyWrongKind, "tax.docx"},
		"Books":  {whyEbook, "e-books"},
		"Cloud":  {whyInCloud, "iCloud"},
		"Bin":    {whyHidden, "hidden"},
		"New":    {whyNotScanned, "Scan again"},
		"Saga":   {whyListed, "1 comic "},
		".":      {whyListed, "1 comic "},
		"Never":  {missing, "nothing here"},
	} {
		if got := why(t, srv, at(rel)); got.Code != want[0] || !strings.Contains(got.Text, want[1]) || got.Listed != (want[0] == whyListed) {
			t.Errorf("%s: %+v, want %v", rel, got, want)
		}
	}
}

func TestWhyAComicIsStillBeingCopied(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	fresh, watch := freshFor, settleFor
	SetSettling(2*time.Minute, time.Millisecond)
	t.Cleanup(func() { SetSettling(fresh, watch) })
	addComics(t, root, "Saga/Saga 001.cbz")
	half := filepath.Join(root, "Saga/Saga 002.cbz")
	putText(t, half, "PK\x03\x04 half")
	mustScan(t, srv, root)
	if n := why(t, srv, half); n.Listed || n.Code != whyCopying {
		t.Errorf("%+v", n)
	}
}

func TestScanSaysWhatItFound(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Saga 002.cbz", "b")
	found := func(series, issues, seriesGone, issuesGone int) {
		t.Helper()
		s := mustScan(t, srv, root)
		if s.Found == nil {
			t.Fatal("nothing told")
		}
		if got := [4]int{s.Found.NewSeries, s.Found.NewIssues, s.Found.RemovedSeries, s.Found.RemovedIssues}; got != [4]int{series, issues, seriesGone, issuesGone} {
			t.Errorf("found %v, want %v", got, [4]int{series, issues, seriesGone, issuesGone})
		}
	}
	found(1, 2, 0, 0)
	found(0, 0, 0, 0)
	addComic(t, root, "Saga/Saga 003.cbz", "c")
	addComic(t, root, "Monstress/Monstress 001.cbz", "d")
	found(1, 2, 0, 0)
	// Another name or place is nothing new.
	os.Rename(filepath.Join(root, "Saga/Saga 003.cbz"), filepath.Join(root, "Saga/Saga #003.cbz"))
	os.Rename(filepath.Join(root, "Monstress"), filepath.Join(root, "Monstress (2015)"))
	found(0, 0, 0, 0)
	addZip(t, filepath.Join(root, "Saga/Saga 004.cbr"), "1.jpg", "2.jpg")
	found(0, 1, 0, 0)
	addZip(t, filepath.Join(root, "Saga/Saga 004.cbz"), "1.jpg", "2.jpg") // listed for the CBR now
	found(0, 0, 0, 0)
	os.Remove(filepath.Join(root, "Saga/Saga 001.cbz"))
	os.RemoveAll(filepath.Join(root, "Monstress (2015)"))
	found(0, 0, 1, 2)

	if _, err := scanWith(t, srv, filepath.Join(root, "never")); err == nil {
		t.Error("scanned a folder that isn't there")
	}
}

func TestSkippedFolderHasAReason(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	addComics(t, root, "Saga/Saga 001.cbz", "Shut/Shut 001.cbz")
	real := readComicDir
	t.Cleanup(func() { readComicDir = real })
	readComicDir = func(dir string) ([]os.DirEntry, error) {
		if filepath.Base(dir) == "Shut" {
			return nil, &os.PathError{Op: "open", Path: dir, Err: os.ErrPermission}
		}
		return real(dir)
	}
	s := mustScan(t, srv, root)
	if len(s.SkippedFolders) != 1 || s.SkippedFolders[0].Code != noAccess || s.SkippedFolders[0].Path != filepath.Join(root, "Shut") ||
		len(s.UnreadableFolders) != 1 || !strings.Contains(s.SkippedFolders[0].Text, "permission") {
		t.Errorf("%+v", s.SkippedFolders)
	}
}

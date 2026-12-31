package archive

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// ReadFront gives what Open does, and unpacks nothing.
func TestReadFront(t *testing.T) {
	unpacked, odd := t.TempDir(), filepath.Join(t.TempDir(), "odd.cbr")
	os.WriteFile(odd, rar4([2]string{"B/3.jpg", "three"}, [2]string{"B/2.jpg", "two"},
		[2]string{"__MACOSX/B/._1.jpg", "junk"}, [2]string{"B/ComicInfo.xml", "<ComicInfo/>"},
		[2]string{"B/1.jpg", "one"}, [2]string{"B/10.jpg", "ten"}), 0o644)
	for _, path := range []string{odd, "testdata/test.cbz", "testdata/rar5.cbr", "testdata/rar5-solid.cbr",
		"testdata/solid.cb7", "testdata/ustar.cbt", "testdata/v7.cbt", "testdata/epub/kcc.epub"} {
		useCBRCache(t, unpacked)
		front, err := ReadFront(path)
		if err != nil || front.PageErr != nil {
			t.Fatalf("%s: %v, %v", path, err, front.PageErr)
		}
		if left, _ := os.ReadDir(unpacked); len(left) > 0 {
			t.Fatalf("%s left %v", path, left)
		}
		useCBRCache(t, "")
		r, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		rc, _, err := r.PageAt(0)
		if err != nil {
			t.Fatal(err)
		}
		page, _ := io.ReadAll(rc)
		rc.Close()
		if !bytes.Equal(front.Page, page) || !bytes.Equal(front.ComicInfo, r.ComicInfoXML()) {
			t.Errorf("%s: %d bytes, details %q; Open has %d and %q", path, len(front.Page), front.ComicInfo, len(page), r.ComicInfoXML())
		}
		r.Close()
	}
}

func TestReadFrontRefused(t *testing.T) {
	useCBRCache(t, t.TempDir())
	for _, name := range []string{"rar5-locked.cbr", "rar5-locked-files.cbr", "locked.cb7"} {
		if f, err := ReadFront("testdata/" + name); err == nil && f.PageErr == nil {
			t.Errorf("%s: %d bytes", name, len(f.Page))
		}
	}
	b, err := os.ReadFile("testdata/rar5.cbr")
	if err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(t.TempDir(), "cut.cbr")
	os.WriteFile(cut, b[:len(b)/2], 0o644)
	if _, err := ReadFront(cut); err == nil {
		t.Error("half a RAR 5 opened")
	}
	old := maxFrontPage
	defer func() { maxFrontPage = old }()
	maxFrontPage = 10
	if f, err := ReadFront("testdata/rar5.cbr"); err != nil || !errors.Is(f.PageErr, ErrTooLarge) || f.Page != nil {
		t.Errorf("a page that is too large: %v, %v", err, f.PageErr)
	}
}

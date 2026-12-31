package archive

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestABadRewriteLeavesTheOriginal(t *testing.T) {
	edit := func(f func(b []byte) []byte) func(string) {
		return func(p string) {
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, f(b), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, damage := range map[string]func(string){
		"empty":           edit(func(b []byte) []byte { return nil }),
		"cut short":       edit(func(b []byte) []byte { return b[:len(b)/2] }),
		"zeros in a page": edit(func(b []byte) []byte { i := bytes.Index(b, []byte("fake-image")); clear(b[i : i+4]); return b }),
		"other details": func(p string) {
			zr, err := zip.OpenReader(p)
			if err != nil {
				t.Fatal(err)
			}
			at, err := zr.File[len(zr.File)-1].DataOffset()
			zr.Close()
			if err != nil {
				t.Fatal(err)
			}
			edit(func(b []byte) []byte { b[at+3] ^= 0xff; return b })(p)
		},
		"gone":        func(p string) { os.Remove(p) },
		"a page less": func(p string) { os.Remove(p); writeTestCbz(t, p, false) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "book.cbz")
			writeStoredCbz(t, path, "")
			before, _ := os.ReadFile(path)
			afterRewrite = damage
			defer func() { afterRewrite = nil }()
			if err := RewriteComicInfoXML(path, []byte("<ComicInfo><Title>New</Title></ComicInfo>")); err == nil {
				t.Error("no error")
			}
			if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
				t.Error("the original changed")
			}
			if left, _ := os.ReadDir(dir); len(left) != 1 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

// writeStoredCbz keeps its pages unpacked, so a test can find them in the file.
func writeStoredCbz(t *testing.T, path, comment string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for _, name := range []string{"001.jpg", "002.jpg", "003.jpg"} {
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		w.Write([]byte("fake-image-" + name))
	}
	zw.SetComment(comment)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestComicThatChangedMeanwhileIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.cbz")
	writeStoredCbz(t, path, "")
	afterRewrite = func(string) {
		os.WriteFile(path, []byte("another app's"), 0o644)
		os.Chtimes(path, time.Now(), time.Now().Add(time.Minute))
	}
	defer func() { afterRewrite = nil }()
	if err := RewriteComicInfoXML(path, []byte("<ComicInfo/>")); err == nil {
		t.Error("no error")
	}
	if b, _ := os.ReadFile(path); string(b) != "another app's" {
		t.Errorf("%q", b)
	}
}

// A page that was damaged before must not keep a comic from getting details, and
// a comment some taggers leave in the zip stays.
func TestRewriteKeepsAnOldDamageAndTheComment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.cbz")
	writeStoredCbz(t, path, `{"ComicBookInfo/1.0":{}}`)
	b, _ := os.ReadFile(path)
	b[bytes.Index(b, []byte("fake-image"))] = 'X'
	os.WriteFile(path, b, 0o644)
	if err := RewriteComicInfoXML(path, []byte("<ComicInfo/>")); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if zr.Comment != `{"ComicBookInfo/1.0":{}}` || len(zr.File) != 4 {
		t.Errorf("%q, %d files", zr.Comment, len(zr.File))
	}
}

package archive

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOpenFront(t *testing.T) {
	cache := t.TempDir()
	SetCBRCacheDir(cache)
	defer SetCBRCacheDir("")
	p := filepath.Join(t.TempDir(), "a.cbt")
	f, _ := os.Create(p)
	tw := tar.NewWriter(f)
	for _, n := range []string{"3.jpg", "2.jpg", "ComicInfo.xml", "4.jpg", "cover.jpg", "._1.jpg", "1.png"} {
		tw.WriteHeader(&tar.Header{Name: n, Size: int64(len(n)), Mode: 0o644, Typeflag: tar.TypeReg})
		tw.Write([]byte(n))
	}
	tw.Close()
	f.Close()

	r, err := OpenFront(p, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.PageNames(); !slices.Equal(got, []string{"cover.jpg", "1.png", "2.jpg"}) || r.PageCount() != 3 {
		t.Errorf("pages %v", got)
	}
	rc, kind, err := r.PageAt(1)
	if err != nil || kind != "image/png" {
		t.Fatalf("%s, %v", kind, err)
	}
	if b, _ := io.ReadAll(rc); string(b) != "1.png" || string(r.ComicInfoXML()) != "ComicInfo.xml" {
		t.Errorf("page %q, info %q", b, r.ComicInfoXML())
	}
	if _, _, err := r.PageAt(3); err == nil {
		t.Error("a page past the front")
	}
	if left, _ := os.ReadDir(cache); len(left) > 0 {
		t.Error("unpacked to disk")
	}
	if _, err := OpenFront(filepath.Join(t.TempDir(), "none.cbr"), 3); err == nil {
		t.Error("opened nothing")
	}
}

// The front of every kind of comic is what Open gives, and nothing is unpacked.
func TestOpenFrontIsLikeOpen(t *testing.T) {
	unpacked := t.TempDir()
	for _, name := range []string{"test.cbz", "rar5.cbr", "rar5-solid.cbr", "solid.cb7", "ustar.cbt", "v7.cbt", "epub/kcc.epub"} {
		first := func(open func(string) (Reader, error)) (page, info []byte) {
			r, err := open("testdata/" + name)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			rc, _, err := r.PageAt(0)
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			page, _ = io.ReadAll(rc)
			return page, r.ComicInfoXML()
		}
		useCBRCache(t, unpacked)
		page, info := first(func(p string) (Reader, error) { return OpenFront(p, 2) })
		if left, _ := os.ReadDir(unpacked); len(left) > 0 {
			t.Fatalf("%s left %v", name, left)
		}
		useCBRCache(t, "")
		if p, i := first(Open); !bytes.Equal(page, p) || !bytes.Equal(info, i) {
			t.Errorf("%s: %d bytes, details %q; Open has %d and %q", name, len(page), info, len(p), i)
		}
	}
	b, err := os.ReadFile("testdata/rar5.cbr")
	if err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(t.TempDir(), "cut.cbr")
	os.WriteFile(cut, b[:300], 0o644) // in the first page
	if _, err := OpenFront(cut, 2); err == nil {
		t.Error("a RAR 5 without a whole page opened")
	}
}

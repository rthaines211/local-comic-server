package archive

import (
	"archive/tar"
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

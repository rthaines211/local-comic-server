package archive

import (
	"os"
	"path/filepath"
	"testing"
)

// ReadComicInfo gives what Open would, without unpacking a CBR's pages.
func TestReadComicInfoLikeOpen(t *testing.T) {
	old := filepath.Join(t.TempDir(), "old.cbr")
	os.WriteFile(old, rar4([2]string{"__MACOSX/._ComicInfo.xml", "junk"}, [2]string{"1.jpg", "one"},
		[2]string{"ComicInfo.xml", "<ComicInfo><Title>T</Title></ComicInfo>"}, [2]string{"2.jpg", "two"}), 0o644)
	bare := filepath.Join(t.TempDir(), "bare.cbr")
	os.WriteFile(bare, rar4([2]string{"1.jpg", "one"}), 0o644)

	for _, path := range []string{"testdata/test.cbz", "testdata/rar5.cbr", "testdata/rar5-solid.cbr", old, bare} {
		useCBRCache(t, "")
		r, err := Open(path)
		if err != nil {
			t.Fatal(path, err)
		}
		want := string(r.ComicInfoXML())
		r.Close()

		cache := t.TempDir()
		useCBRCache(t, cache)
		got, err := ReadComicInfo(path)
		if err != nil || string(got) != want {
			t.Errorf("%s: %q, %v, want %q", path, got, err, want)
		}
		if left, _ := os.ReadDir(cache); len(left) != 0 {
			t.Errorf("%s: unpacked %v", path, left)
		}
	}
	if got, err := ReadComicInfo("testdata/locked.pdf"); got != nil || err != nil {
		t.Errorf("a PDF: %q, %v", got, err)
	}
	broken := filepath.Join(t.TempDir(), "broken.cbz")
	os.WriteFile(broken, []byte("not a zip"), 0o644)
	if _, err := ReadComicInfo(broken); err == nil {
		t.Error("a broken file gave no error")
	}
}

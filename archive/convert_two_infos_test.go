package archive

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

// Two comics packed in one CBR: a CBZ has room at the top for one ComicInfo.xml.
func TestConvertToCbzKeepsACbrWithTwoComicInfos(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.cbr")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, name := range []string{"1/ComicInfo.xml", "1/01.jpg", "2/ComicInfo.xml", "2/01.jpg"} {
		w, _ := zw.Create(name)
		w.Write([]byte(name))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got, err := ConvertToCbz(src); err == nil {
		t.Errorf("converted to %s", got)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("the CBR is gone: %v", err)
	}
}

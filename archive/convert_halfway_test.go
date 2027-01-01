package archive

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func comicToConvert() []byte {
	var files [][2]string
	for i := range 8 {
		files = append(files, [2]string{fmt.Sprintf("%02d.jpg", i+1), strings.Repeat(fmt.Sprintf("page %d ", i), 3000)})
	}
	return rar4(files...)
}

// One byte is wrong, anywhere in the pages.
func TestConvertWithADamagedPage(t *testing.T) {
	useCBRCache(t, t.TempDir())
	whole := comicToConvert()
	for _, at := range []int{len(whole) / 10, len(whole) / 3, len(whole) / 2, len(whole) - 200} {
		bad := append([]byte(nil), whole...)
		bad[at] ^= 0x40
		src := filepath.Join(t.TempDir(), "Saga 001.cbr")
		write(t, src, bad)
		wantKept(t, src, bad)
	}
}

// Another comic has the name already: both stay as they were.
func TestConvertBesideAnotherComic(t *testing.T) {
	useCBRCache(t, t.TempDir())
	dir := t.TempDir()
	src, other := filepath.Join(dir, "Saga 001.cbr"), filepath.Join(dir, "Saga 001.cbz")
	write(t, src, comicToConvert())
	write(t, other, []byte("another one"))
	if _, err := ConvertToCbz(src); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("err = %v", err)
	}
	if b, _ := os.ReadFile(other); string(b) != "another one" {
		t.Error("the other comic changed")
	}
	if b, _ := os.ReadFile(src); string(b) != string(comicToConvert()) {
		t.Error("the CBR changed")
	}
	if all, _ := os.ReadDir(dir); len(all) != 2 {
		t.Errorf("left behind: %v", all)
	}
}

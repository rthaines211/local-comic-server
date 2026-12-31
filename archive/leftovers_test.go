package archive

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoveLeftovers(t *testing.T) {
	dir := t.TempDir()
	useCBRCache(t, dir)
	old := time.Now().Add(-25 * time.Hour)
	folder := func(name string, when time.Time, files ...string) {
		p := filepath.Join(dir, name)
		os.Mkdir(p, 0o755)
		for _, f := range files {
			os.WriteFile(filepath.Join(p, f), []byte("x"), 0o644)
		}
		os.Chtimes(p, when, when)
	}
	folder("0123456789ab_Crashed", old, ".raw_000001.jpg")
	folder("pdf_0123456789abcdef_Crashed", old, ".page-1")
	folder("0123456789ab_Busy", time.Now(), ".raw_000001.jpg")
	folder("0123456789ab_Done", old, "page_0000.jpg", ".extracted")
	folder("pdfium", old, "compiled")
	folder("avif", old, "compiled")

	EvictCBRCache() // also without a size limit

	for name, want := range map[string]bool{
		"0123456789ab_Crashed": false, "pdf_0123456789abcdef_Crashed": false,
		"0123456789ab_Busy": true, "0123456789ab_Done": true, "pdfium": true, "avif": true,
	} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s: there %v, want %v", name, err == nil, want)
		}
	}
}

// What a crash left doesn't end up among the pages of the next try.
func TestUnpackOverLeftover(t *testing.T) {
	useCBRCache(t, t.TempDir())
	dir := filepath.Join(cbrCacheDir, cbrCacheKey("testdata/rar5.cbr"))
	os.Mkdir(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "page_0000.webp"), []byte("old"), 0o644)
	r, err := Open("testdata/rar5.cbr")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.PageCount() != len(rar5Pages) {
		t.Errorf("%d pages, want %d", r.PageCount(), len(rar5Pages))
	}
}

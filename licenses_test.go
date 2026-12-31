package main

import (
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"
)

// The Mac app shows these as UTF-8 (LCS > Licenses). One Latin-1 "©" in PDFium's
// once left that page with only an error.
func TestLicenseFilesAreUTF8(t *testing.T) {
	files, err := filepath.Glob("LICENSE*")
	if err != nil || len(files) < 2 {
		t.Fatalf("license files: %v, %v", files, err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !utf8.Valid(b) {
			t.Errorf("%s isn't UTF-8", f)
		}
	}
}

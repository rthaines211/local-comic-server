package incloud

import (
	"os"
	"path/filepath"
	"testing"
)

// What is on the disk is read as ever once downloads are refused. A file that is
// only in iCloud can't be made in a test.
func TestDownloadNothing(t *testing.T) {
	if err := DownloadNothing(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "a.cbz")
	if err := os.WriteFile(path, []byte("comic"), 0o644); err != nil {
		t.Fatal(err)
	}
	if Only(path) {
		t.Error("a file on the disk is in the cloud")
	}
	if err := Read(path); err != nil {
		t.Error(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "comic" {
		t.Errorf("%q, %v", b, err)
	}
	if list, err := ReadDir(filepath.Dir(path)); err != nil || len(list) != 1 {
		t.Errorf("%v, %v", list, err)
	}
}

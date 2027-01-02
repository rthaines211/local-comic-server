package writeback

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func TestSweepLeftovers(t *testing.T) {
	st, root := setupTestStore(t)
	store.SetLibraryRoots([]string{root})
	defer store.SetLibraryRoots(nil)
	series := filepath.Join("Image", "Saga [2012]")
	dir := filepath.Join(root, series)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	comic := filepath.Join(dir, "issue.cbz")
	writeTestCbz(t, comic)
	seedIssue(t, st, root, series, "issue.cbz", store.IssueMetadataPatch{})
	whole, err := os.ReadFile(comic)
	if err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(root, OriginalsFolder, series)
	os.MkdirAll(kept, 0o755)

	half := whole[:len(whole)/2]
	day := 25 * time.Hour
	files := []struct {
		path  string
		data  []byte
		age   time.Duration
		stays bool
	}{
		{filepath.Join(dir, ".rewrite-1.cbz"), half, day, false},
		{filepath.Join(dir, ".convert-2.cbz"), nil, day, false},
		{filepath.Join(root, ".gutter-write-test-77"), nil, day, false},
		{filepath.Join(kept, "issue.cbz.part"), half, day, false},

		{filepath.Join(dir, ".rewrite-3.cbz"), half, 2 * time.Hour, true}, // another LCS may be at it
		{filepath.Join(dir, ".rewrite-4.cbz"), []byte("something of someone's"), day, true},
		{filepath.Join(dir, ".rewrite-five.cbz"), nil, day, true},
		{filepath.Join(root, ".gutter-write-test-78"), []byte("x"), day, true},
		{filepath.Join(root, ".rewrite-6.cbz"), half, day, true}, // no comic beside it
		{filepath.Join(kept, "other.cbz.part"), half, day, true},
		{filepath.Join(dir, "half.cbz"), half, day, true},
		{comic, whole, day, true},
	}
	for _, f := range files {
		if err := os.WriteFile(f.path, f.data, 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-f.age)
		os.Chtimes(f.path, at, at)
	}
	link := filepath.Join(dir, ".rewrite-9.cbz")
	if err := os.Symlink(comic, link); err != nil {
		t.Fatal(err)
	}

	if n, _ := SweepLeftovers(st, []string{root}, func() bool { return false }); n != 0 {
		t.Errorf("%d files went from a sweep that was told to stop", n)
	}
	n, size := SweepLeftovers(st, []string{root}, func() bool { return true })
	if n != 4 || size != int64(2*len(half)) {
		t.Errorf("%d files of %d bytes went, want 4 of %d", n, size, 2*len(half))
	}
	for _, f := range files {
		if _, err := os.Stat(f.path); (err == nil) != f.stays {
			t.Errorf("%s: there=%v, want %v", f.path, err == nil, f.stays)
		}
	}
	if _, err := os.Lstat(link); err != nil {
		t.Error("the link went")
	}
}

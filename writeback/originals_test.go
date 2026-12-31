package writeback

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// keeper writes what waits, and keeps the comics as they were.
func keeper(st *store.Store, root string) *Worker {
	store.SetLibraryRoots([]string{root})
	w := New(st, []string{root}, "", time.Millisecond, nil)
	w.KeepOriginals = func() bool { return true }
	return w
}

func retitle(t *testing.T, st *store.Store, id, title string) {
	t.Helper()
	if err := st.UpdateIssueMetadata(id, store.IssueMetadataPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if err := st.EnqueueWriteback(id); err != nil {
		t.Fatal(err)
	}
}

func TestAComicIsKeptAsItWasOnce(t *testing.T) {
	st, root := setupTestStore(t)
	for _, name := range []string{"a.cbz", "b.cbr"} {
		path := filepath.Join(root, "Saga (2012)", name)
		before := comicWith(t, path, "ComicInfo.xml", "<ComicInfo><Title>Old</Title></ComicInfo>")
		id := seedIssue(t, st, root, "Saga (2012)", name, store.IssueMetadataPatch{Title: sp("New")})
		w := keeper(st, root)
		for w.ProcessOne() {
		}
		copy := filepath.Join(root, OriginalsFolder, "Saga (2012)", name)
		if b, err := os.ReadFile(copy); err != nil || !bytes.Equal(b, before) {
			t.Fatalf("%s: the copy isn't the comic as it was: %v", name, err)
		}
		r, err := archive.Open(copy)
		if err != nil || r.PageCount() != 1 {
			t.Fatalf("%s: the copy doesn't open: %v", name, err)
		}
		r.Close()
		if name == "b.cbr" {
			id = store.PathToID("Saga (2012)/b.cbz")
		}
		retitle(t, st, id, "Newer")
		for w.ProcessOne() {
		}
		x, _ := archive.ReadDetails(filepath.Join(root, "Saga (2012)", name[:1]+".cbz"))
		has(t, name, string(x), "<Title>Newer</Title>")
	}
	n, size, dirs := Originals([]string{root})
	if n != 2 || size == 0 || len(dirs) != 1 {
		t.Errorf("%d kept, %d bytes, %v", n, size, dirs)
	}
}

// Someone puts a better scan in the comic's place: that is another original.
func TestAnotherFileOfTheSameNameIsKeptToo(t *testing.T) {
	st, root := setupTestStore(t)
	path := filepath.Join(root, "Saga", "a.cbz")
	first := comicWith(t, path, "ComicInfo.xml", "<ComicInfo><Title>Old</Title></ComicInfo>")
	id := seedIssue(t, st, root, "Saga", "a.cbz", store.IssueMetadataPatch{Title: sp("New")})
	w := keeper(st, root)
	w.ProcessOne()
	os.Remove(path)
	second := comicWith(t, path, "ComicInfo.xml", "<ComicInfo><Title>A better scan</Title></ComicInfo>")
	retitle(t, st, id, "Newer")
	w.ProcessOne()
	at := filepath.Join(root, OriginalsFolder, "Saga")
	one, _ := os.ReadFile(filepath.Join(at, "a.cbz"))
	two, _ := os.ReadFile(filepath.Join(at, "a (2).cbz"))
	if !bytes.Equal(one, first) || !bytes.Equal(two, second) {
		t.Error("one of the two isn't kept")
	}
}

func TestNoRoomForTheCopyNoWriting(t *testing.T) {
	st, root := setupTestStore(t)
	path := filepath.Join(root, "Saga", "a.cbz")
	before := comicWith(t, path, "ComicInfo.xml", "<ComicInfo><Title>Old</Title></ComicInfo>")
	seedIssue(t, st, root, "Saga", "a.cbz", store.IssueMetadataPatch{Title: sp("New")})
	was := free
	free = func(string) (int64, bool) { return spare, true }
	defer func() { free = was }()
	w := keeper(st, root)
	var said error
	w.OnResult = func(_ string, err error) { said = err }
	w.ProcessOne()
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) || said == nil {
		t.Errorf("written all the same: %v", said)
	}
	if n, _, _ := Originals([]string{root}); n != 0 {
		t.Errorf("%d kept", n)
	}
}

func TestCopyWhereAFileCantHaveTwoNames(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a.cbz"), filepath.Join(dir, "b.cbz")
	os.WriteFile(from, []byte("a comic"), 0o644)
	os.WriteFile(to+".part", []byte("left from a copy that was cut off"), 0o644)
	fi, _ := os.Stat(from)
	if err := copyWhole(from, to, fi); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(to); string(b) != "a comic" {
		t.Errorf("%q", b)
	}
	if left, _ := os.ReadDir(dir); len(left) != 2 {
		t.Errorf("left behind: %v", left)
	}
}

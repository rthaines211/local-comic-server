package archive

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// testdata/rar5*.cbr were made with rar 7.00: `rar a -r -m5` (rar5.cbr, with a
// Mac's junk files in it), `-s` (solid) and `-hpabc` (locked). page3.png is the
// one RAR really compressed; the others it stored.
var rar5Pages = []string{ // sha-256 of page1, page2, page3, page10
	"01a7e765831e5584bf9ea50184c13874c8f15aff342a26d8f32f40f5aaa32410",
	"9ae22585105cb924588c96327cf7cf79395b64b1be4a7adfe79e8dc3c48f1e53",
	"7261e49b88a2f61f97992569fce4d91327ca62c500d19081e08f79fcb2a112a8",
	"4c44766579cc9cf92cff8c5a690fb3009fae60c69238bf1e42acdaaaa3cc32f9",
}

// evicting are the tidyings that a test has comics start in the background.
var evicting sync.WaitGroup

// Tidying takes its turn in the other tests. In the background it would look
// through the next test's folder, and read the settings while that one changes them.
func init() { evictSoon = EvictCBRCache }

func useCBRCache(t *testing.T, dir string) {
	t.Helper()
	evicting.Wait()
	old := cbrCacheDir
	cbrCacheDir = dir
	t.Cleanup(func() {
		evicting.Wait()
		cbrCacheDir = old
	})
}

func pageHashes(t *testing.T, r Reader) []string {
	t.Helper()
	var out []string
	for i := 0; i < r.PageCount(); i++ {
		rc, _, err := r.PageAt(i)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		out = append(out, hex.EncodeToString(sum[:]))
	}
	return out
}

func TestOpenRAR5(t *testing.T) {
	for _, cache := range []string{"", t.TempDir()} { // in memory, and unpacked to disk
		useCBRCache(t, cache)
		for _, name := range []string{"rar5.cbr", "rar5-solid.cbr"} {
			r, err := Open("testdata/" + name)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got := pageHashes(t, r); strings.Join(got, " ") != strings.Join(rar5Pages, " ") {
				t.Errorf("%s (cache %q): pages = %v", name, cache, got)
			}
			if !strings.Contains(string(r.ComicInfoXML()), "<Series>Made Up</Series>") {
				t.Errorf("%s: ComicInfo = %q", name, r.ComicInfoXML())
			}
			r.Close()
		}
	}
}

func TestOpenRAR5Refused(t *testing.T) {
	cache := t.TempDir()
	useCBRCache(t, cache)
	whole, err := os.ReadFile("testdata/rar5.cbr")
	if err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(t.TempDir(), "cut.cbr")
	os.WriteFile(cut, whole[:1000], 0o644) // in the first page
	for _, path := range []string{"testdata/rar5-locked.cbr", cut} {
		if r, err := Open(path); err == nil {
			t.Errorf("%s opened with %d pages", path, r.PageCount())
		}
	}
	if left, _ := os.ReadDir(cache); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// The next issue is not the next part of this one, though it is named like it.
func TestRAR5DoesNotReadTheNextFile(t *testing.T) {
	useCBRCache(t, "")
	dir := t.TempDir()
	whole, _ := os.ReadFile("testdata/rar5.cbr")
	os.WriteFile(filepath.Join(dir, "Saga 001.cbr"), whole, 0o644)
	os.WriteFile(filepath.Join(dir, "Saga 002.cbr"), whole, 0o644)
	r, err := Open(filepath.Join(dir, "Saga 001.cbr"))
	if err != nil || r.PageCount() != 4 {
		t.Fatalf("%v, %v", r, err)
	}
}

func TestOpenCBRManyAtOnce(t *testing.T) {
	useCBRCache(t, t.TempDir())
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			r, err := Open("testdata/rar5.cbr")
			if err != nil {
				t.Error(err)
			} else if r.PageCount() != 4 {
				t.Errorf("%d pages", r.PageCount())
			}
		})
	}
	wg.Wait()
}

// rar4 is a RAR 4 archive with its files stored as they are.
func rar4(files ...[2]string) []byte {
	var b bytes.Buffer
	b.WriteString("Rar!\x1a\x07\x00")
	block := func(head []byte) {
		binary.Write(&b, binary.LittleEndian, uint16(crc32.ChecksumIEEE(head)))
		b.Write(head)
	}
	le := binary.LittleEndian
	block(append([]byte{0x73, 0, 0, 13, 0}, make([]byte, 6)...))
	for _, f := range files {
		name, data := f[0], f[1]
		h := []byte{0x74, 0x00, 0x80}
		h = le.AppendUint16(h, uint16(32+len(name)))
		h = le.AppendUint32(h, uint32(len(data)))
		h = le.AppendUint32(h, uint32(len(data)))
		h = append(h, 3)
		h = le.AppendUint32(h, crc32.ChecksumIEEE([]byte(data)))
		h = le.AppendUint32(h, 0x5a21_0000)
		h = append(h, 20, 0x30)
		h = le.AppendUint16(h, uint16(len(name)))
		h = le.AppendUint32(h, 0o100644)
		block(append(h, name...))
		b.WriteString(data)
	}
	block([]byte{0x7b, 0, 0x40, 7, 0})
	return b.Bytes()
}

func TestOpenRAR4WithoutMacJunk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.cbr")
	os.WriteFile(path, rar4([2]string{"B/2.jpg", "two"}, [2]string{"B/1.jpg", "one"},
		[2]string{"__MACOSX/B/._1.jpg", "junk"}, [2]string{"B/._2.jpg", "junk"},
		[2]string{"B/ComicInfo.xml", "<ComicInfo/>"}), 0o644)
	for _, cache := range []string{"", t.TempDir()} {
		useCBRCache(t, cache)
		r, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if r.PageCount() != 2 || string(r.ComicInfoXML()) != "<ComicInfo/>" {
			t.Fatalf("pages %v, info %q", r.PageNames(), r.ComicInfoXML())
		}
		for i, want := range []string{"one", "two"} {
			rc, _, _ := r.PageAt(i)
			if b, _ := io.ReadAll(rc); string(b) != want {
				t.Errorf("page %d = %q", i, b)
			}
			rc.Close()
		}
	}
}

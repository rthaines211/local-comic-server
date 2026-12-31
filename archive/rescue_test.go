package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// tenPages are pages that don't pack, so that a cut is where its share says.
func tenPages() (pages [][2]string) {
	r := rand.New(rand.NewSource(1))
	for i := range 10 {
		b := make([]byte, 3000+100*i)
		r.Read(b)
		pages = append(pages, [2]string{fmt.Sprintf("page %02d.jpg", i+1), string(b)})
	}
	return pages
}

// streamed is a zip written in one go: the sizes come after each file.
func streamed(t *testing.T, method uint16, files ...[2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, f := range files {
		p, err := w.CreateHeader(&zip.FileHeader{Name: f[0], Method: method})
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(p, f[1])
	}
	w.Close()
	return b.Bytes()
}

func tarOf(files ...[2]string) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range files {
		w.WriteHeader(&tar.Header{Name: f[0], Mode: 0o644, Size: int64(len(f[1])), Format: tar.FormatUSTAR})
		io.WriteString(w, f[1])
	}
	w.Close()
	return b.Bytes()
}

// shown is what a comic's pages hold, "" for one that isn't shown.
func shown(t *testing.T, r Reader) (out []string) {
	t.Helper()
	for i := range r.PageCount() {
		rc, _, err := r.PageAt(i)
		if err != nil {
			out = append(out, "")
			continue
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			b = nil
		}
		out = append(out, string(b))
	}
	return out
}

func contents(pages [][2]string) (out []string) {
	for _, p := range pages {
		out = append(out, p[1])
	}
	return out
}

func TestCutOffComicShowsItsWholePages(t *testing.T) {
	pages := tenPages()
	for name, whole := range map[string][]byte{
		"stored.cbz":            zipOf(t, 0, zip.Store, pages...),
		"stored, streamed.cbz":  streamed(t, zip.Store, pages...),
		"deflated.cbz":          streamed(t, zip.Deflate, pages...),
		"zip.cbr":               zipOf(t, 0, zip.Store, pages...),
		"deflated zip.cbr":      streamed(t, zip.Deflate, pages...),
		"rar4.cbr":              rar4(pages...),
		"rar4 called a zip.cbz": rar4(pages...),
		"tar.cbt":               tarOf(pages...),
	} {
		for _, cache := range []string{"", t.TempDir()} {
			useCBRCache(t, cache)
			path := filepath.Join(t.TempDir(), name)
			cut := whole[:len(whole)*2/3]
			write(t, path, cut)
			n := 0 // how many pages are in it
			for n < 10 && bytes.Contains(cut, []byte(pages[n][1])) {
				n++
			}
			if strings.HasPrefix(name, "deflated") {
				n = 7 // they pack a little worse than not at all
			}
			if n < 6 || n > 7 {
				t.Fatalf("%s: %d pages in two thirds", name, n)
			}
			for range 2 { // the second time from what the first left
				r, err := Open(path)
				if err != nil {
					t.Errorf("%s: %v", name, err)
					break
				}
				if got := shown(t, r); !reflect.DeepEqual(got, contents(pages[:n])) {
					t.Errorf("%s: %d pages, want the first %d", name, len(got), n)
				}
				if cut, damaged := Flaws(r); !cut || damaged != nil {
					t.Errorf("%s: incomplete %v, damaged %v", name, cut, damaged)
				}
				r.Close()
			}
			if _, err := Inspect(path); Problem(path, err) != Incomplete {
				t.Errorf("%s: Inspect: %v", name, err)
			}
			if names, err := PageNames(path); err != nil || len(names) != n || names[n-1] != pages[n-1][0] {
				t.Errorf("%s: names %v, %v", name, names, err)
			}
			if r, err := OpenFront(path, 2); err != nil {
				t.Errorf("%s: OpenFront: %v", name, err)
			} else {
				r.Close()
			}

			// Nothing may write what is left over the file.
			if err := RewriteComicInfoXML(path, []byte("<ComicInfo/>")); err == nil {
				t.Errorf("%s was rewritten", name)
			}
			if out, err := ConvertToCbz(path); err == nil && out != path {
				t.Errorf("%s was converted to %s", name, out)
			}
			wantKept(t, path, cut)

			// The whole one in its place is no longer called incomplete.
			write(t, path, whole)
			r, err := Open(path)
			if err != nil {
				t.Fatalf("%s, whole: %v", name, err)
			}
			if cut, damaged := Flaws(r); cut || damaged != nil || !reflect.DeepEqual(shown(t, r), contents(pages)) {
				t.Errorf("%s, whole: incomplete %v, damaged %v, %d pages", name, cut, damaged, r.PageCount())
			}
			r.Close()
		}
	}
}

// Only the list at the end is missing: all pages are there.
func TestZipWithoutItsListIsWhole(t *testing.T) {
	pages := tenPages()
	b := zipOf(t, 0, zip.Store, pages...)
	path := filepath.Join(t.TempDir(), "a.cbz")
	write(t, path, b[:bytes.Index(b, []byte("PK\x01\x02"))+60])
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if cut, _ := Flaws(r); cut || r.PageCount() != 10 {
		t.Errorf("incomplete %v, %d pages", cut, r.PageCount())
	}
}

// Every cut of a comic opens or fails as damaged, and never shows half a page.
func TestAnyCut(t *testing.T) {
	useCBRCache(t, "")
	pages := tenPages()[:3]
	for i := range pages {
		pages[i][1] = pages[i][1][:100]
	}
	all := contents(pages)
	for name, whole := range map[string][]byte{
		"a.cbz": zipOf(t, 0, zip.Store, pages...), "b.cbz": streamed(t, zip.Store, pages...), "c.cbz": streamed(t, zip.Deflate, pages...),
		"d.cbr": rar4(pages...), "e.cbr": zipOf(t, 0, zip.Store, pages...),
	} {
		for n := range whole {
			path := filepath.Join(t.TempDir(), name)
			write(t, path, whole[:n])
			r, err := Open(path)
			if err != nil {
				if p := Problem(path, err); p != Damaged && p != Empty {
					t.Errorf("%s cut at %d: %q, %v", name, n, p, err)
				}
				continue
			}
			got := shown(t, r)
			if len(got) > 3 || !reflect.DeepEqual(got, append([]string(nil), all[:len(got)]...)) {
				t.Errorf("%s cut at %d: %d pages, not the first ones", name, n, len(got))
			}
			r.Close()
		}
	}
}

func TestDamagedPageIsSkipped(t *testing.T) {
	pages := tenPages()
	whole := rar4(pages...)
	inPage6 := bytes.Index(whole, []byte(pages[5][1])) + 1000
	rar5, err := os.ReadFile("testdata/rar5.cbr")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		data  []byte
		at    int
		count int
	}{
		{"rar4.cbr", whole, inPage6, 10},
		{"rar5.cbr", rar5, 3000, 4},
	} {
		for _, cache := range []string{"", t.TempDir()} {
			useCBRCache(t, cache)
			good := filepath.Join(t.TempDir(), "good "+c.name)
			write(t, good, c.data)
			r, err := Open(good)
			if err != nil {
				t.Fatal(err)
			}
			want := shown(t, r)
			r.Close()

			bad := bytes.Clone(c.data)
			for i := range 20 {
				bad[c.at+i] ^= 0xff
			}
			path := filepath.Join(t.TempDir(), c.name)
			write(t, path, bad)
			for range 2 {
				r, err := Open(path)
				if err != nil {
					t.Fatalf("%s: %v", c.name, err)
				}
				cut, damaged := Flaws(r)
				if cut || len(damaged) != 1 || r.PageCount() != c.count {
					t.Fatalf("%s: incomplete %v, damaged %v, %d pages", c.name, cut, damaged, r.PageCount())
				}
				got := shown(t, r)
				got[damaged[0]], want[damaged[0]] = "", ""
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s: another page than %v is wrong", c.name, damaged)
				}
				r.Close()
			}
			if out, err := ConvertToCbz(path); err == nil {
				t.Errorf("converted to %s", out)
			}
			wantKept(t, path, bad)
		}
	}
}

// A page that failed because the disk is full isn't called damaged.
func TestFullDiskIsNoDamagedPage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cbr")
	write(t, path, rar4(tenPages()...))
	full := &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}
	_, _, _, err := walkPages(path, func(name string, _ bool, write func(io.Writer) error) error {
		if strings.Contains(name, "04") {
			return full
		}
		return write(io.Discard)
	})
	if !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("%v", err)
	}
}

func TestPageNamesInTheOrderShown(t *testing.T) {
	useCBRCache(t, "")
	files := [][2]string{{"10.jpg", "a"}, {"2.jpg", "b"}, {"cover.jpg", "c"}, {"a.txt", "d"}}
	for name, data := range map[string][]byte{"a.cbz": zipOf(t, 0, zip.Store, files...), "a.cbr": rar4(files...), "a.cbt": tarOf(files...)} {
		path := filepath.Join(t.TempDir(), name)
		write(t, path, data)
		names, err := PageNames(path)
		if err != nil || !slices.Equal(names, []string{"cover.jpg", "2.jpg", "10.jpg"}) {
			t.Errorf("%s: %v, %v", name, names, err)
		}
		r, _ := Open(path)
		if got := shown(t, r); !slices.Equal(got, []string{"c", "b", "a"}) {
			t.Errorf("%s: %v", name, got)
		}
		r.Close()
	}
}

package archive

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// zipEntries is what a zip holds, by name.
func zipEntries(t *testing.T, path string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func write(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// wantKept checks that a refused conversion left just the CBR.
func wantKept(t *testing.T, src string, want []byte) {
	t.Helper()
	newPath, err := ConvertToCbz(src)
	if err == nil {
		t.Fatalf("converted to %s", newPath)
	}
	if got, _ := os.ReadFile(src); string(got) != string(want) {
		t.Error("the CBR changed")
	}
	if all, _ := os.ReadDir(filepath.Dir(src)); len(all) != 1 {
		t.Errorf("left behind: %v", all)
	}
}

// A better scan took the place of the comic LCS had unpacked.
func TestConvertReadsTheFileNotThePagesKept(t *testing.T) {
	useCBRCache(t, t.TempDir())
	src := filepath.Join(t.TempDir(), "Saga 001.cbr")
	write(t, src, rar4([2]string{"1.jpg", "old one"}, [2]string{"2.jpg", "old two"}))
	if r, err := Open(src); err != nil || r.PageCount() != 2 {
		t.Fatal(r, err)
	}
	write(t, src, rar4([2]string{"1.jpg", "new one"}, [2]string{"2.jpg", "new two"}, [2]string{"3.jpg", "new three"}))

	got, err := ConvertToCbz(src)
	if err != nil {
		t.Fatal(err)
	}
	e := zipEntries(t, got)
	if len(e) != 3 || e["1.jpg"] != "new one" || e["2.jpg"] != "new two" || e["3.jpg"] != "new three" {
		t.Errorf("converted to %q", e)
	}
}

// The same when it is only read, also when the new file has the same size.
func TestReplacedCBRShowsItsNewPages(t *testing.T) {
	useCBRCache(t, t.TempDir())
	src := filepath.Join(t.TempDir(), "Saga 001.cbr")
	for i, text := range []string{"old", "new"} {
		write(t, src, rar4([2]string{"1.jpg", text}))
		os.Chtimes(src, time.Time{}, time.Unix(int64(1000+i), 0))
		r, err := Open(src)
		if err != nil {
			t.Fatal(err)
		}
		rc, _, err := r.PageAt(0)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(rc); string(b) != text {
			t.Errorf("page = %q, want %q", b, text)
		}
		rc.Close()
	}
}

func TestConvertBringsEverythingAlong(t *testing.T) {
	useCBRCache(t, t.TempDir())
	src := filepath.Join(t.TempDir(), "Saga 001.cbr")
	write(t, src, rar4([2]string{"B/10.jpg", "ten"}, [2]string{"B/2.jpg", "two"}, [2]string{"B/3.jxl", "three"},
		[2]string{"B/4.JXL", "four"}, [2]string{"B/scan.txt", "by me"}, [2]string{"B/ComicInfo.xml", "<ComicInfo/>"},
		[2]string{"__MACOSX/B/._2.jpg", "junk"}, [2]string{"B/._3.jxl", "junk"}))
	got, err := ConvertToCbz(src)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"B/10.jpg": "ten", "B/2.jpg": "two", "B/3.jxl": "three", "B/4.JXL": "four", "B/scan.txt": "by me", "ComicInfo.xml": "<ComicInfo/>"}
	e := zipEntries(t, got)
	for name, text := range want {
		if e[name] != text {
			t.Errorf("%s = %q, want %q", name, e[name], text)
		}
	}
	if len(e) != len(want) {
		t.Errorf("entries %q", e)
	}
	r, err := Open(got)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if names := strings.Join(r.PageNames(), " "); names != "B/2.jpg B/3.jxl B/4.JXL B/10.jpg" {
		t.Errorf("pages %s", names)
	}
}

func TestConvertRAR5(t *testing.T) {
	useCBRCache(t, t.TempDir())
	for _, name := range []string{"rar5.cbr", "rar5-solid.cbr"} {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), name)
		write(t, src, b)
		got, err := ConvertToCbz(src)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		r, err := Open(got)
		if err != nil {
			t.Fatal(err)
		}
		if h := pageHashes(t, r); strings.Join(h, " ") != strings.Join(rar5Pages, " ") {
			t.Errorf("%s: pages = %v", name, h)
		}
		if !strings.Contains(string(r.ComicInfoXML()), "<Series>Made Up</Series>") {
			t.Errorf("%s: ComicInfo = %q", name, r.ComicInfoXML())
		}
		r.Close()
	}
}

// Whatever can't be read in full stays a CBR: it's the only copy.
func TestConvertRefusesWhatItCantReadInFull(t *testing.T) {
	useCBRCache(t, t.TempDir())
	big := strings.Repeat("page ", 40000) // several reads
	whole := rar4([2]string{"1.jpg", big}, [2]string{"2.jpg", "two two two"})
	flipped := func(at int) []byte {
		b := []byte(string(whole))
		b[at] ^= 1
		return b
	}
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	rar5 := read("rar5.cbr")
	for name, b := range map[string][]byte{
		"cut in the last page":      whole[:len(whole)-12],
		"cut in the first page":     whole[:1000],
		"cut in a header":           whole[:len(whole)-7-11-20],
		"wrong byte in page 1":      flipped(500),
		"wrong byte in page 2":      flipped(len(whole) - 7 - 3),
		"only pages LCS can't show": rar4([2]string{"1.jp2", "one"}, [2]string{"2.jp2", "two"}),
		"RAR 5 cut":                 rar5[:len(rar5)*2/3],
		"RAR 5 with a password":     read("rar5-locked.cbr"),
		"RAR 5 page kept as a link": read("rar5-copies.cbr"), // rar a -oi1:1000, page 4 is page 1
		"nothing":                   {},
	} {
		t.Run(name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "Saga 001.cbr")
			write(t, src, b)
			wantKept(t, src, b)
		})
	}
}

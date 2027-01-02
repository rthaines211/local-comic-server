package archive

import (
	"archive/zip"
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

// halfWritten gives what LCS writes of the comic at src, in each place where it
// can be stopped, to try.
func halfWritten(t *testing.T, whole []byte, try func(name string, half []byte)) {
	t.Helper()
	step := max(len(whole)/60, 1)
	for n := 0; n < len(whole); n += step {
		try("cut", whole[:n])
	}
	for n := max(0, len(whole)-40); n <= len(whole); n++ {
		try("nearly whole", whole[:n])
	}
}

func comicOf(t *testing.T, path string, entries ...[2]string) {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for i, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e[0], Method: []uint16{zip.Store, zip.Deflate}[i%2]})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(e[1]))
	}
	zw.Close()
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func randomText(seed int64, n int) string {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return string(b)
}

func TestHalfARewriteIsInTheComicBesideIt(t *testing.T) {
	dir := t.TempDir()
	comic, other := filepath.Join(dir, "Saga 001.cbz"), filepath.Join(dir, "Saga 002.cbz")
	comicOf(t, comic, [2]string{"p/", ""}, [2]string{"p/1.jpg", randomText(1, 90_000)}, [2]string{"p/2.jpg", randomText(2, 70_000)},
		[2]string{"p/3.jpg", ""}, [2]string{"p/ComicInfo.xml", "<ComicInfo/>"}, [2]string{"p/4.jpg", randomText(4, 9000)})
	comicOf(t, other, [2]string{"p/", ""}, [2]string{"p/1.jpg", randomText(7, 90_000)}, [2]string{"p/2.jpg", randomText(8, 70_000)})

	var whole []byte
	afterRewrite = func(path string) { whole, _ = os.ReadFile(path) }
	defer func() { afterRewrite = nil }()
	was, _ := os.ReadFile(comic)
	if err := RewriteComicInfoXML(comic, bytes.Repeat([]byte("<ComicInfo><Title>x</Title></ComicInfo>"), 99)); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(comic, was, 0o644)

	half := filepath.Join(dir, ".rewrite-123.cbz")
	halfWritten(t, whole, func(name string, b []byte) {
		os.WriteFile(half, b, 0o644)
		if !AllElsewhere(half, []string{other, comic}) {
			t.Errorf("%s at %d of %d: not seen as left behind", name, len(b), len(whole))
		}
	})
	// The first 200 bytes hold no page yet, or hardly.
	for n := 2000; n < len(whole); n += len(whole) / 40 {
		os.WriteFile(half, whole[:n], 0o644)
		if AllElsewhere(half, []string{other}) {
			t.Fatalf("cut at %d, and the comic it is of isn't there", n)
		}
	}
	// A byte of a page that is different, anywhere.
	for n := 300; n < 160_000; n += 7001 {
		b := bytes.Clone(whole)
		b[n] ^= 1
		os.WriteFile(half, b, 0o644)
		if AllElsewhere(half, []string{other, comic}) {
			t.Errorf("byte %d is different, and that wasn't seen", n)
		}
	}
}

func TestHalfAConversionIsInTheComicBesideIt(t *testing.T) {
	for _, name := range []string{"rar4.cbr", "rar5.cbr", "rar5-solid.cbr", "rar4-solid.cbr", "solid.cb7", "ustar.cbt"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			b, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			comic := filepath.Join(dir, name)
			os.WriteFile(comic, b, 0o644)
			var z bytes.Buffer
			if _, err := copyToZip(&z, comic, ""); err != nil {
				t.Fatal(err)
			}
			half := filepath.Join(dir, ".convert-9.cbz")
			halfWritten(t, z.Bytes(), func(where string, b []byte) {
				os.WriteFile(half, b, 0o644)
				if !AllElsewhere(half, []string{comic}) {
					t.Errorf("%s at %d of %d: not seen as left behind", where, len(b), z.Len())
				}
			})
			comicOf(t, half, [2]string{"1.jpg", "another"}, [2]string{"2.jpg", "comic"})
			if AllElsewhere(half, []string{comic}) {
				t.Error("another comic's pages")
			}
		})
	}
}

func TestWhatIsNotAHalfWrittenComicStays(t *testing.T) {
	dir := t.TempDir()
	comic := filepath.Join(dir, "a.cbz")
	comicOf(t, comic, [2]string{"1.jpg", "one"}, [2]string{"2.jpg", "two"}, [2]string{"3.jpg", "three"})
	half := filepath.Join(dir, ".rewrite-1.cbz")
	for name, entries := range map[string][][2]string{
		"a page more":      {{"1.jpg", "one"}, {"2.jpg", "two"}, {"3.jpg", "three"}, {"4.jpg", "four"}},
		"a page longer":    {{"1.jpg", "one and"}, {"2.jpg", "two"}},
		"a page shorter":   {{"1.jpg", "on"}, {"2.jpg", "two"}},
		"another name":     {{"01.jpg", "one"}},
		"details in there": {{"1.jpg", "one"}, {"x/ComicInfo.xml", "typed by hand"}},
	} {
		comicOf(t, half, entries...)
		if AllElsewhere(half, []string{comic}) {
			t.Error(name)
		}
	}
	for name, b := range map[string]string{"text": "my notes, not a comic", "zeros": string(make([]byte, 5000)), "two": "ab"} {
		os.WriteFile(half, []byte(b), 0o644)
		if AllElsewhere(half, []string{comic}) {
			t.Error(name)
		}
	}
	for name, want := range map[string]bool{".rewrite-1.cbz": true, ".convert-88.cbz": true, ".rewrite-a.cbz": false,
		"rewrite-1.cbz": false, ".rewrite-1.cbz.bak": false, ".rewrite-.cbz": false} {
		if IsLeftoverName(name) != want {
			t.Error(name)
		}
	}
}

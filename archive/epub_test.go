package archive

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type wantEPUB struct {
	Pages                                                                     []string
	RTL                                                                       bool
	Series, Number, Title, Writer, Penciller, Publisher, Genre, Date, Summary string
	Error                                                                     string
}

// The same files and answers as SpinRack's own ePUB tests.
func TestEPUBsAsTheyArePacked(t *testing.T) {
	data, err := os.ReadFile("testdata/epub/expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]wantEPUB
	if err := json.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}
	for name, want := range all {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("testdata/epub", name)
			r, err := OpenEPUB(path)
			check := CheckEPUB(path)
			if want.Error != "" {
				for _, err := range []error{err, check} {
					if !errors.Is(err, ErrEPUB) ||
						errors.Is(err, ErrEPUBText) != (want.Error == "text") ||
						errors.Is(err, ErrEPUBLocked) != (want.Error == "locked") {
						t.Errorf("%v, want %s", err, want.Error)
					}
				}
				return
			}
			if err != nil || check != nil {
				t.Fatal(err, check)
			}
			defer r.Close()
			if got := r.PageNames(); !slices.Equal(got, want.Pages) {
				t.Errorf("pages %q\nwant  %q", got, want.Pages)
			}
			if r.RightToLeft != want.RTL {
				t.Errorf("right to left: %v", r.RightToLeft)
			}
			for i := range r.PageCount() {
				rc, ct, err := r.PageAt(i)
				if err != nil {
					t.Fatal(err)
				}
				_, format, err := image.DecodeConfig(rc)
				if err != nil || ct != "image/"+format {
					t.Errorf("page %d: %s for a %s, %v", i, ct, format, err)
				}
			}
			var info struct {
				Series, Number, Title, Writer, Penciller, Publisher, Genre, Summary string
				Year, Month                                                         int
			}
			if x := r.ComicInfoXML(); x != nil {
				if err := xml.Unmarshal(x, &info); err != nil {
					t.Fatal(err)
				}
			}
			date := ""
			if info.Year > 0 {
				date = fmt.Sprintf("%d-%02d", info.Year, info.Month)
			}
			got := []string{info.Series, info.Number, info.Title, info.Writer, info.Penciller, info.Publisher, info.Genre, info.Summary, date}
			if w := []string{want.Series, want.Number, want.Title, want.Writer, want.Penciller, want.Publisher, want.Genre, want.Summary, want.Date}; !slices.Equal(got, w) {
				t.Errorf("info %q\nwant %q", got, w)
			}
		})
	}
}

// Every cut of a good book opens, or fails as damaged; none may panic.
func TestEPUBDamaged(t *testing.T) {
	good, err := os.ReadFile("testdata/epub/store_manga.epub")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "x.epub")
	for i := 0; i < len(good); i += 97 {
		bad := bytes.Clone(good)
		for j := i; j < min(i+8, len(bad)); j++ {
			bad[j] ^= 0x5a
		}
		os.WriteFile(path, bad, 0o644)
		if r, err := OpenEPUB(path); err == nil {
			for p := range r.PageCount() {
				r.PageAt(p)
			}
			r.Close()
		}
	}
	os.WriteFile(path, good[:len(good)/2], 0o644)
	if _, err := OpenEPUB(path); !errors.Is(err, zip.ErrFormat) || errors.Is(err, ErrEPUB) {
		t.Errorf("half a file: %v", err)
	}
	if _, err := OpenEPUB(path + "gone"); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrEPUB) {
		t.Errorf("no file: %v", err)
	}
}

func writeEPUB(t *testing.T, files ...[2]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.epub")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range files {
		w, _ := zw.Create(e[0])
		io.WriteString(w, e[1])
	}
	if err := errors.Join(zw.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

// A web page built to unpack to gigabytes is not read to its end.
func TestEPUBMarkupBomb(t *testing.T) {
	path := writeEPUB(t,
		[2]string{"o.opf", `<package><manifest><item id="a" href="a.xhtml"/></manifest><spine><itemref idref="a"/></spine></package>`},
		[2]string{"a.xhtml", "<html>" + strings.Repeat(" ", epubMaxFile+1)})
	if _, err := OpenEPUB(path); !errors.Is(err, ErrEPUB) {
		t.Error(err)
	}
}

func TestEPUBPagesThatNestForEver(t *testing.T) {
	path := writeEPUB(t,
		[2]string{"o.opf", `<package><manifest><item id="a" href="a.xhtml"/></manifest><spine><itemref idref="a"/></spine></package>`},
		[2]string{"a.xhtml", `<iframe src="b.xhtml"/>`}, [2]string{"b.xhtml", `<iframe src="a.xhtml"/>`})
	if _, err := OpenEPUB(path); !errors.Is(err, ErrEPUB) {
		t.Error(err)
	}
}

// The other stores' locks, each known by its file.
func TestEPUBLockFiles(t *testing.T) {
	for _, name := range []string{"META-INF/sinf.xml", "META-INF/license.lcpl"} {
		if _, err := OpenEPUB(writeEPUB(t, [2]string{name, "x"}, [2]string{"1.jpg", "x"})); !errors.Is(err, ErrEPUBLocked) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEPUBHasNoFormerPageOrder(t *testing.T) {
	if names, err := ImageEntryNames("testdata/epub/kcc.epub"); names != nil || err != nil {
		t.Errorf("%q, %v: an ePUB's order never came from names", names, err)
	}
}

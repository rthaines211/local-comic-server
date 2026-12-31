package archive

import (
	"archive/tar"
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

// A MetronInfo.xml counts only without a ComicInfo.xml, however the comic is
// packed and whichever comes first.
func TestMetronInfoIsTheSecondChoice(t *testing.T) {
	SetCBRCacheDir(t.TempDir())
	defer SetCBRCacheDir("")
	write := func(name string, files []string) string {
		path := filepath.Join(t.TempDir(), name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if filepath.Ext(name) == ".cbz" {
			zw := zip.NewWriter(f)
			defer zw.Close()
			for _, n := range files {
				w, _ := zw.Create(n)
				w.Write([]byte(n))
			}
			return path
		}
		tw := tar.NewWriter(f)
		defer tw.Close()
		for _, n := range files {
			tw.WriteHeader(&tar.Header{Name: n, Size: int64(len(n)), Mode: 0o644, Typeflag: tar.TypeReg})
			tw.Write([]byte(n))
		}
		return path
	}
	for _, c := range []struct {
		want  string
		files []string
	}{
		{"x/MetronInfo.xml", []string{"1.jpg", "x/MetronInfo.xml", "2.jpg"}},
		{"ComicInfo.xml", []string{"MetronInfo.xml", "1.jpg", "ComicInfo.xml"}},
		{"ComicInfo.xml", []string{"ComicInfo.xml", "MetronInfo.xml", "1.jpg"}},
		{"", []string{"1.jpg", "__MACOSX/._MetronInfo.xml"}},
	} {
		for _, name := range []string{"a.cbz", "a.cbt"} {
			path := write(name, c.files)
			check := func(how string, got []byte, err error) {
				if err != nil || string(got) != c.want {
					t.Errorf("%s %v, %s: %q, %v", name, c.files, how, got, err)
				}
			}
			got, err := ReadDetails(path)
			check("ReadDetails", got, err)
			got, err = Inspect(path)
			check("Inspect", got, err)
			for how, open := range map[string]func(string) (Reader, error){
				"OpenFront": func(p string) (Reader, error) { return OpenFront(p, 1) }, "Open": Open,
				"openCBR": func(p string) (Reader, error) {
					if name == "a.cbz" {
						return OpenCBZ(p)
					}
					return openCBR(p)
				},
			} {
				r, err := open(path)
				if err != nil {
					t.Fatal(how, err)
				}
				check(how, r.ComicInfoXML(), nil)
				r.Close()
			}
			comic, metron, err := ReadBothDetails(path)
			if err != nil || string(comic) == "" && string(metron) != c.want || string(comic) != "" && string(comic) != c.want {
				t.Errorf("both: %q, %q, %v", comic, metron, err)
			}
		}
	}
}

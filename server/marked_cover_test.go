package server

import (
	"archive/tar"
	"os"
	"path/filepath"
	"testing"
)

func TestTheMarkedPageIsTheCover(t *testing.T) {
	dir := t.TempDir()
	mark := func(page string) []byte {
		return []byte(`<ComicInfo><Pages><Page Image="0" Type="Story"/><Page Image="` + page + `" Type="FrontCover"/></Pages></ComicInfo>`)
	}
	b, r, g := picture(t, 40, 60, blue), picture(t, 40, 60, red), picture(t, 40, 60, green)
	wide := picture(t, 80, 60, green, red)
	for name, c := range map[string]struct {
		want  string
		files []any
	}{
		"marked":           {"red", []any{"ComicInfo.xml", mark("2"), "1.jpg", b, "2.jpg", b, "3.jpg", r}},
		"not marked":       {"blue", []any{"1.jpg", b, "2.jpg", b, "3.jpg", r}},
		"far in":           {"red", []any{"ComicInfo.xml", mark("14"), "01.jpg", b, "02.jpg", b, "03.jpg", b, "04.jpg", b, "05.jpg", b, "06.jpg", b, "07.jpg", b, "08.jpg", b, "09.jpg", b, "10.jpg", b, "11.jpg", b, "12.jpg", b, "13.jpg", b, "14.jpg", b, "15.jpg", r, "16.jpg", g}},
		"damaged":          {"blue", []any{"ComicInfo.xml", mark("1"), "1.jpg", b, "2.jpg", r[:40], "3.jpg", g}},
		"past the end":     {"blue", []any{"ComicInfo.xml", mark("9"), "1.jpg", b, "2.jpg", r}},
		"front and back":   {"red", []any{"ComicInfo.xml", mark("2"), "1.jpg", b, "2.jpg", b, "3.jpg", wide}},
		"by the old order": {"red", []any{"ComicInfo.xml", mark("1"), "1.jpg", b, "2.jpg", r, "cover.jpg", g}},
	} {
		for _, kind := range []string{".cbz", ".cbt"} {
			path := filepath.Join(dir, name+kind)
			if kind == ".cbz" {
				writeZipOf(t, path, c.files...)
			} else {
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				tw := tar.NewWriter(f)
				for i := 0; i < len(c.files); i += 2 {
					data := c.files[i+1].([]byte)
					tw.WriteHeader(&tar.Header{Name: c.files[i].(string), Size: int64(len(data)), Mode: 0o644, Typeflag: tar.TypeReg})
					tw.Write(data)
				}
				tw.Close()
				f.Close()
			}
			cover, err := comicCover(path)
			if err != nil || !cover.made {
				t.Errorf("%s%s: %v", name, kind, err)
				continue
			}
			if got := shows(t, cover.data); got[:len(c.want)] != c.want {
				t.Errorf("%s%s: %s, want %s", name, kind, got, c.want)
			}
		}
	}
}

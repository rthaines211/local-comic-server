package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// Pages of kinds that didn't count before came in between the others.
func TestReadingPlacesStayWhenMorePagesCount(t *testing.T) {
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	writeTestZip(t, filepath.Join(srv.ComicDirs[0], "S/a.cbz"), "1.jpg", "2.jfif", "3.jpg", "4.bmp", "5.jpg", "6.jpg")
	id := pathToID("S/a.cbz")
	srv.Store.UpsertProgress(store.Progress{ComicID: id, CurrentPage: 2, TotalPages: 4}) // 5.jpg
	srv.Store.DB().Exec(`UPDATE reading_progress SET updated_at = datetime('now', '-1 hour')`)
	for _, m := range []string{pageOrderMigration, junkPageMigration, coverPageMigration} {
		srv.Store.MarkMigrationDone(m)
	}
	for range 2 {
		srv.MigratePageOrder()
		if p, _ := srv.Store.GetProgress(id); p.CurrentPage != 4 || p.TotalPages != 6 {
			t.Errorf("at %d of %d, want 4 of 6", p.CurrentPage, p.TotalPages)
		}
	}
}

// A strip's cover and preview are its top.
func TestStripIsCutToItsTop(t *testing.T) {
	srv, root := coverServer(t)
	top, rest := picture(t, 800, 1200, red), picture(t, 800, 1200, blue)
	strip := onTop(t, top, rest, rest, rest, rest)
	writeZipOf(t, filepath.Join(root, "W/1.cbz"), "1.jpg", strip)
	id := pathToID("W/1.cbz")
	wantCover(t, srv, "/comics/"+id+"/cover", "red 700x1050")
	wantCover(t, srv, "/comics/"+id+"/pages/0/thumbnail", "red 300x450")
	if got := get(srv.NewRouter(), "/comics/"+id+"/pages/0").Body.Bytes(); !bytes.Equal(got, strip) {
		t.Error("the page itself isn't whole")
	}

	// One saved as a strip by an earlier version is made again.
	path := filepath.Join(srv.CoverDir, "comic_"+id+".jpg")
	os.WriteFile(path, withNote(strip, coverNote(comicStamp(filepath.Join(root, "W/1.cbz")))), 0o644)
	k := keeper(t, srv)
	k.ask(id)
	k.makeAsked()
	saved, _ := os.ReadFile(path)
	if got := shows(t, saved); got != "red 700x1050" {
		t.Error(got)
	}
}

func onTop(t *testing.T, parts ...[]byte) []byte {
	t.Helper()
	first, _ := jpeg.Decode(bytes.NewReader(parts[0]))
	w, h := first.Bounds().Dx(), first.Bounds().Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h*len(parts)))
	for i, p := range parts {
		img, err := jpeg.Decode(bytes.NewReader(p))
		if err != nil {
			t.Fatal(err)
		}
		for y := range h {
			for x := range w {
				out.Set(x, i*h+y, img.At(x, y))
			}
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, out, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Each comic in a pack is a chapter.
func TestPackHasChapters(t *testing.T) {
	srv, root := coverServer(t)
	page := picture(t, 60, 90, green)
	dir := t.TempDir()
	var files []any
	for _, n := range []string{"Saga 001", "Saga 002"} {
		p := filepath.Join(dir, n+".cbz")
		writeZipOf(t, p, "1.jpg", page, "2.jpg", page, "3.jpg", page)
		b, _ := os.ReadFile(p)
		files = append(files, n+".cbz", b)
	}
	writeZipOf(t, filepath.Join(root, "Saga/Saga 001-002.cbz"), files...)
	id := pathToID("Saga/Saga 001-002.cbz")
	var info struct {
		PageCount int `json:"page_count"`
		Chapters  []struct {
			Page  int
			Title string
		}
	}
	rec := get(srv.NewRouter(), "/comics/"+id+"/info")
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.PageCount != 6 || len(info.Chapters) != 2 || info.Chapters[1].Page != 3 || !strings.Contains(info.Chapters[1].Title, "002") {
		t.Errorf("%s", rec.Body)
	}
	wantCover(t, srv, "/comics/"+id+"/cover", "green 60x90")
}

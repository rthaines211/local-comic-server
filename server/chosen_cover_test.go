package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPickACover(t *testing.T) {
	srv, root := coverServer(t)
	writeZipOf(t, filepath.Join(root, "S", "S 1.cbz"), "1.jpg", picture(t, 700, 1000, red))
	writeZipOf(t, filepath.Join(root, "S", "S 2.cbz"), "1.jpg", picture(t, 700, 1000, green))
	writeZipOf(t, filepath.Join(root, "S", "S 3.cbz"), "1.txt", []byte("no picture"))
	writeZipOf(t, filepath.Join(root, "Other", "O 1.cbz"), "1.jpg", picture(t, 700, 1000, blue))
	mustScan(t, srv, root)
	k := keeper(t, srv)
	const url, usual, picked = "/library/s/cover", "red 700x1000", "green 700x1000"
	wantCover(t, srv, url, usual)

	two := pathToID("S/S 2.cbz")
	stale := func() { mustExec(t, srv.Store, `UPDATE series SET updated_at = '2020-01-01 00:00:00'`) }
	fresh := func() bool {
		sr, err := srv.Store.GetSeries("s")
		return err == nil && sr.UpdatedAt.Year() > 2020
	}
	var answer struct{ Was string }
	stale()
	if code := call(t, srv, "PUT", url, `{"comic_id": "`+two+`"}`, &answer); code != 200 || answer.Was != "" {
		t.Fatalf("%d, was %q", code, answer.Was)
	}
	wantCover(t, srv, url, picked)
	if !fresh() {
		t.Error("devices don't hear of it")
	}
	var details struct {
		CoverComic string `json:"cover_comic"`
	}
	if call(t, srv, "GET", "/series/s/details", "", &details); details.CoverComic != two {
		t.Errorf("details say %q", details.CoverComic)
	}

	// A scan, the keeper, and a cover that was deleted.
	stale()
	mustScan(t, srv, root)
	k.makeSeries()
	wantCover(t, srv, url, picked)
	if fresh() {
		t.Error("a scan made the cover again")
	}
	os.Remove(k.file("series_s.jpg"))
	wantCover(t, srv, url, picked)
	os.Remove(k.file("series_s.jpg"))
	k.makeSeries()
	wantCover(t, srv, url, picked)

	// The comic is renamed, here and in Finder.
	if code := call(t, srv, "PUT", "/comics/"+two+"/rename", `{"name": "S 002"}`, nil); code != 200 {
		t.Fatalf("rename = %d", code)
	}
	if err := os.Rename(filepath.Join(root, "S", "S 002.cbz"), filepath.Join(root, "S", "S 2 (2012).cbz")); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	two = pathToID("S/S 2 (2012).cbz")
	if sr, _ := srv.Store.GetSeries("s"); sr.ChosenCover != two {
		t.Errorf("after a rename the pick is %q", sr.ChosenCover)
	}
	k.makeSeries()
	wantCover(t, srv, url, picked)

	// Its picture changes.
	writeZipOf(t, filepath.Join(root, "S", "S 2 (2012).cbz"), "1.jpg", picture(t, 700, 1000, blue), "2.jpg", picture(t, 70, 100, blue))
	later := time.Now().Add(time.Minute)
	os.Chtimes(filepath.Join(root, "S", "S 2 (2012).cbz"), later, later)
	mustScan(t, srv, root)
	k.makeSeries()
	wantCover(t, srv, url, "blue 700x1000")

	for body, want := range map[string]int{
		`{"comic_id": "` + pathToID("Other/O 1.cbz") + `"}`: 400,
		`{"comic_id": "` + pathToID("S/S 3.cbz") + `"}`:     422, // has no picture
		`{}`: 400,
	} {
		if code := call(t, srv, "PUT", url, body, nil); code != want {
			t.Errorf("%s = %d, want %d", body, code, want)
		}
	}
	wantCover(t, srv, url, "blue 700x1000")

	if code := call(t, srv, "DELETE", url, "", &answer); code != 200 || answer.Was != two {
		t.Fatalf("%d, was %q", code, answer.Was)
	}
	wantCover(t, srv, url, usual)
	k.makeSeries()
	wantCover(t, srv, url, usual)

	// The picked comic is deleted.
	call(t, srv, "PUT", url, `{"comic_id": "`+two+`"}`, nil)
	os.Remove(filepath.Join(root, "S", "S 2 (2012).cbz"))
	mustScan(t, srv, root)
	k.makeSeries()
	wantCover(t, srv, url, usual)
}

// It wins over the picture kept in the folder, and can be one of a joined series.
func TestPickACoverOverTheFoldersAndFromAJoinedSeries(t *testing.T) {
	srv, root := coverServer(t)
	writeZipOf(t, filepath.Join(root, "S", "S 1.cbz"), "1.jpg", picture(t, 700, 1000, red))
	writeZipOf(t, filepath.Join(root, "S more", "S 2.cbz"), "1.jpg", picture(t, 700, 1000, green))
	if err := os.WriteFile(filepath.Join(root, "S", "cover.jpg"), picture(t, 700, 1000, blue), 0o644); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	k := keeper(t, srv)
	k.makeSeries()
	wantCover(t, srv, "/library/s/cover", "blue 700x1000")
	if err := srv.Store.ShowTogether("s-more", "s"); err != nil {
		t.Fatal(err)
	}
	for color, id := range map[string]string{"red": pathToID("S/S 1.cbz"), "green": pathToID("S more/S 2.cbz")} {
		if code := call(t, srv, "PUT", "/library/s/cover", `{"comic_id": "`+id+`"}`, nil); code != 200 {
			t.Fatalf("%s = %d", color, code)
		}
		mustScan(t, srv, root)
		k.makeSeries()
		wantCover(t, srv, "/library/s/cover", color+" 700x1000")
	}
	call(t, srv, "PUT", "/library/s/cover", `{"comic_id": "`+pathToID("S more/S 2.cbz")+`"}`, nil)
	if code := call(t, srv, "DELETE", "/library/s-more/joined-to", "", nil); code != 204 {
		t.Fatal(code)
	}
	k.makeSeries()
	wantCover(t, srv, "/library/s/cover", "blue 700x1000")
	if rec := get(srv.NewRouter(), "/library/s-more/cover"); !strings.HasPrefix(shows(t, rec.Body.Bytes()), "green") {
		t.Error("the other series lost its cover")
	}
}

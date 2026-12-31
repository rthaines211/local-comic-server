package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

type shownSeries struct {
	ID, Name, Publisher, Description string
	Year                             int
}

// seriesShown is a series in /library, after checking that its own page and /sync
// say the same.
func seriesShown(t *testing.T, srv *Server, id string) shownSeries {
	t.Helper()
	find := func(url string, into any) {
		t.Helper()
		rec := get(srv.NewRouter(), url)
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil || rec.Code != 200 {
			t.Fatalf("%s: %d %v", url, rec.Code, err)
		}
	}
	var list []shownSeries
	var one shownSeries
	var sync struct{ Series []shownSeries }
	find("/library", &list)
	find("/library/"+id, &one)
	find("/sync?since=0", &sync)
	for _, l := range [][]shownSeries{list, sync.Series} {
		found := false
		for _, s := range l {
			if s.ID == id {
				found = true
				if s != one {
					t.Errorf("shown as %+v and as %+v", s, one)
				}
			}
		}
		if !found {
			t.Fatalf("%s isn't listed", id)
		}
	}
	return one
}

func wantSeriesShown(t *testing.T, srv *Server, id, name, publisher string, year int, about string) {
	t.Helper()
	if got, want := seriesShown(t, srv, id), (shownSeries{id, name, publisher, about, year}); got != want {
		t.Errorf("shown as %+v\nwant     %+v", got, want)
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rescan(t *testing.T, srv *Server) {
	t.Helper()
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
}

const sagaJSON = `{"version": "1.0.2", "metadata": {"type": "comicSeries", "publisher": "Image", "name": "Saga: Deluxe", "comicid": 1, "year": 2012,
	"description_text": "<p>Two soldiers.</p>", "description_formatted": null}}`

func TestSeriesJSON(t *testing.T) {
	srv, root := coverServer(t)
	page := picture(t, 40, 60, red)
	dir := filepath.Join(root, "Saga Dlx (2012)")
	info := `<ComicInfo><Year>2015</Year></ComicInfo>`
	writeZipOf(t, filepath.Join(dir, "Saga 030.cbz"), "1.jpg", page, "ComicInfo.xml", []byte(info))
	rescan(t, srv) // a library from before
	id := "saga-dlx-2012"
	wantSeriesShown(t, srv, id, "Saga Dlx (2012)", "", 2015, "")

	before, _ := srv.Store.GetSeries(id)
	srv.Store.DB().Exec(`UPDATE series SET updated_at = '2020-01-01 00:00:00'`)
	writeFile(t, filepath.Join(dir, "series.json"), sagaJSON)
	rescan(t, srv)
	wantSeriesShown(t, srv, id, "Saga: Deluxe (2012)", "Image Comics", 2012, "Two soldiers.")
	if after, _ := srv.Store.GetSeries(id); after.UpdatedAt.Before(before.UpdatedAt) {
		t.Error("devices aren't told")
	} else if store.NameTyped(after) {
		t.Error("its name counts as typed")
	}

	srv.Store.DB().Exec(`UPDATE series SET updated_at = '2020-01-01 00:00:00'`)
	rescan(t, srv)
	if s, _ := srv.Store.GetSeries(id); s.UpdatedAt.Year() != 2020 {
		t.Error("a scan with no news has devices sync the series again")
	}

	writeFile(t, filepath.Join(dir, "series.json"), `{"metadata": {"name": "Sag`) // half written
	rescan(t, srv)
	wantSeriesShown(t, srv, id, "Saga: Deluxe (2012)", "Image Comics", 2012, "Two soldiers.")

	writeFile(t, filepath.Join(dir, "series.json"), `{"metadata": {"name": "Saga", "year": 2013}}`)
	rescan(t, srv)
	wantSeriesShown(t, srv, id, "Saga (2013)", "", 2013, "")

	os.Remove(filepath.Join(dir, "series.json"))
	rescan(t, srv)
	wantSeriesShown(t, srv, id, "Saga Dlx (2012)", "", 2015, "")
}

// What a person typed, or matched, stays, whatever comes with the comics.
func TestSeriesJSONGivesWay(t *testing.T) {
	srv, root := coverServer(t)
	srv.ComicDirs = []string{root}
	page := picture(t, 40, 60, red)
	for _, name := range []string{"Typed", "Blank", "Matched", "Tagged", "Renamed Back"} {
		files := []any{"1.jpg", page}
		if name == "Tagged" {
			files = append(files, "ComicInfo.xml", []byte(`<ComicInfo><Publisher>Skybound</Publisher></ComicInfo>`))
		}
		writeZipOf(t, filepath.Join(root, "DC", name, name+" 001.cbz"), files...)
		writeFile(t, filepath.Join(root, "DC", name, "series.json"), sagaJSON)
	}
	rescan(t, srv)
	p := func(s string) *string { return &s }
	n := func(i int) *int { return &i }
	for id, patch := range map[string]store.SeriesMetadataPatch{
		"dc--typed":        {Name: p("My Name"), Publisher: p("Mine"), Year: n(1999), Description: p("My words")},
		"dc--blank":        {Publisher: p(""), Year: n(0), Description: p("")},
		"dc--renamed-back": {Name: p("Renamed Back")}, // what its folder is called
	} {
		if err := srv.Store.UpdateSeriesMetadata(id, patch); err != nil {
			t.Fatal(err)
		}
		srv.Store.TouchSeries(id) // as the handler does
	}
	if err := srv.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{SeriesID: "dc--matched", VolumeID: 5, Publisher: "Oni Press",
		StartYear: 2001, Description: "From the match", Creators: "[]", Status: "confirmed"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		wantSeriesShown(t, srv, "dc--typed", "My Name", "Mine", 1999, "My words")
		wantSeriesShown(t, srv, "dc--blank", "Saga: Deluxe (2012)", "", 0, "")
		wantSeriesShown(t, srv, "dc--renamed-back", "Renamed Back", "Image Comics", 2012, "Two soldiers.")
		wantSeriesShown(t, srv, "dc--matched", "Saga: Deluxe (2012)", "Oni Press", 2001, "From the match")
		wantSeriesShown(t, srv, "dc--tagged", "Saga: Deluxe (2012)", "Skybound", 2012, "Two soldiers.")
		later := time.Now().Add(time.Hour)
		for _, name := range []string{"Typed", "Blank", "Matched", "Tagged", "Renamed Back"} {
			os.Chtimes(filepath.Join(root, "DC", name, "series.json"), later, later) // read again
		}
		rescan(t, srv)
	}
}

func TestPublisherFromFolderAbove(t *testing.T) {
	srv, _ := coverServer(t)
	root := filepath.Join(t.TempDir(), "Comics")
	dark := filepath.Join(t.TempDir(), "Dark Horse")
	srv.ComicDirs = []string{root, dark}
	page := picture(t, 40, 60, red)
	for _, path := range []string{"Marvel/X Men/X Men 001.cbz", "Marvel/Events/Civil War/Civil War 1.cbz", "Marvel/Loose Hero 001.cbz", "Marvel/Other Hero 001.cbz",
		"Batman/Batman 001.cbz", "Image/Image 001.cbz", "DC/Naruto/Volume 1/Naruto 001.cbz"} {
		writeZipOf(t, filepath.Join(root, path), "1.jpg", page)
	}
	writeZipOf(t, filepath.Join(root, "Marvel/Tagged/Tagged 001.cbz"), "1.jpg", page, "ComicInfo.xml", []byte(`<ComicInfo><Publisher>Icon</Publisher></ComicInfo>`))
	writeZipOf(t, filepath.Join(dark, "Hellboy/Hellboy 001.cbz"), "1.jpg", page)
	rescan(t, srv)
	got := map[string]string{}
	all, _ := srv.Store.ListSeries()
	for _, s := range all {
		got[s.Name] = s.Publisher
	}
	for name, want := range map[string]string{"X Men": "Marvel", "Civil War": "Marvel", "Loose Hero": "Marvel", "Other Hero": "Marvel", "Tagged": "Icon",
		"Batman": "", "Image": "", "Naruto": "DC Comics", "Hellboy": "Dark Horse Comics"} {
		if p, ok := got[name]; !ok || p != want {
			t.Errorf("%s: %q, want %q (listed: %v)", name, p, want, ok)
		}
	}

	// Moved to another publisher's folder, and then tagged.
	os.Rename(filepath.Join(root, "Marvel/X Men"), filepath.Join(root, "Batman/X Men"))
	rescan(t, srv)
	all, _ = srv.Store.ListSeries()
	for _, s := range all {
		if s.Name == "X Men" && s.Publisher != "" {
			t.Errorf("X Men is still from %s", s.Publisher)
		}
	}
}

func TestCoverFromFolder(t *testing.T) {
	srv, root := coverServer(t)
	k := keeper(t, srv)
	dir := filepath.Join(root, "Saga")
	writeZipOf(t, filepath.Join(dir, "Saga 001.cbz"), "1.jpg", picture(t, 400, 600, red))
	writeZipOf(t, filepath.Join(root, "Plain", "Plain 001.cbz"), "1.jpg", picture(t, 400, 600, red))
	scan := func(want string) {
		t.Helper()
		rescan(t, srv)
		k.makeSeries()
		wantCover(t, srv, "/library/saga/cover", want)
		wantCover(t, srv, "/library/plain/cover", "red 400x600")
	}
	scan("red 400x600")
	srv.Store.DB().Exec(`UPDATE series SET updated_at = '2020-01-01 00:00:00'`)
	writeFile(t, filepath.Join(dir, "Folder.JPG"), string(picture(t, 1400, 2100, blue)))
	writeFile(t, filepath.Join(dir, "._cover.jpg"), "a Mac's own")
	scan("blue 700x1050")
	if s, _ := srv.Store.GetSeries("saga"); s.UpdatedAt.Year() == 2020 {
		t.Error("devices keep the old cover")
	}
	writeFile(t, filepath.Join(dir, "cover.jpg"), string(picture(t, 900, 600, green))) // wins, and is kept whole
	scan("green 700x466")

	writeFile(t, filepath.Join(dir, "cover.jpg"), "no picture")
	scan("red 400x600")
	made, _ := os.Stat(k.file("series_saga.jpg"))
	scan("red 400x600")
	if again, _ := os.Stat(k.file("series_saga.jpg")); !again.ModTime().Equal(made.ModTime()) {
		t.Error("a broken picture is tried in every scan")
	}
	os.Remove(filepath.Join(dir, "cover.jpg"))
	scan("blue 700x1050")
	os.Remove(filepath.Join(dir, "Folder.JPG"))
	scan("red 400x600")

	// Without a saved cover it is made when asked for.
	writeFile(t, filepath.Join(dir, "poster.png"), string(picture(t, 400, 600, blue)))
	rescan(t, srv)
	os.Remove(k.file("series_saga.jpg"))
	wantCover(t, srv, "/library/saga/cover", "blue 400x600")

	// The comic's own cover stays its own.
	wantCover(t, srv, "/comics/"+pathToID("Saga/Saga 001.cbz")+"/cover", "red 400x600")
}

func TestKeptWithTwinAndVolumes(t *testing.T) {
	srv, root := coverServer(t)
	k := keeper(t, srv)
	page := picture(t, 400, 600, red)
	for _, path := range []string{"Rook: Exodus (2024)/Rook 001.cbz", "Rook: Exodus (2024)/Rook 002.cbz", "Rook Exodus (2024)/Rook 003.cbz", "Naruto/Volume 1/Naruto 001.cbz", "Naruto/Volume 2/Naruto 009.cbz"} {
		writeZipOf(t, filepath.Join(root, path), "1.jpg", page)
	}
	for _, dir := range []string{"Rook Exodus (2024)", "Naruto"} {
		writeFile(t, filepath.Join(root, dir, "cover.jpg"), string(picture(t, 400, 600, blue)))
		writeFile(t, filepath.Join(root, dir, "series.json"), `{"metadata": {"name": "Named", "year": 2024, "description_text": "About"}}`)
	}
	// In the library folder itself it is nobody's.
	writeZipOf(t, filepath.Join(root, "Loose 001.cbz"), "1.jpg", page)
	writeFile(t, filepath.Join(root, "cover.jpg"), string(picture(t, 400, 600, blue)))
	writeFile(t, filepath.Join(root, "series.json"), sagaJSON)
	rescan(t, srv)
	k.makeSeries()
	for _, id := range []string{"rook-exodus-2024", "naruto"} {
		wantSeriesShown(t, srv, id, "Named (2024)", "", 2024, "About")
		wantCover(t, srv, "/library/"+id+"/cover", "blue 400x600")
	}
	wantSeriesShown(t, srv, "loose", "Loose", "", 0, "")
	wantCover(t, srv, "/library/loose/cover", "red 400x600")
}

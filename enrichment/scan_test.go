package enrichment_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/store"
)

func comic(t *testing.T, info string, path ...string) {
	t.Helper()
	p := filepath.Join(path...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("001.jpg")
	if err := jpeg.Encode(w, image.NewGray(image.Rect(0, 0, 20, 30)), nil); err != nil {
		t.Fatal(err)
	}
	if info != "" {
		w, _ = z.Create("ComicInfo.xml")
		fmt.Fprintf(w, "<ComicInfo>%s</ComicInfo>", info)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// From folders on disk to what each series is matched to.
func TestFoldersFindTheirSeries(t *testing.T) {
	site := &testvine.Site{}
	saga := site.Add("Saga", 2012, 72, "Image")
	site.Add("Saga", 2013, 11, "Urban Comics")
	night := site.Add("Nightwing", 2016, 22, "DC Comics")
	spidey := site.Add("The Amazing Spider-Man", 2018, 93, "Marvel")
	site.Add("Amazing Spider-Man", 2018, 80, "Panini Comics")
	site.Add("The Amazing Spider-Man", 2014, 20, "Marvel")
	wars := site.Add("Star Wars", 2015, 75, "Marvel")
	site.Add("Star Wars", 2015, 68, "Panini Verlag")
	site.Add("Twin", 2015, 10, "DC Comics")
	site.Add("Twin", 2015, 9, "Elsewhere")

	aqua := site.Add("Aquaman", 2016, 66, "DC Comics")
	site.Add("Aquaman", 2011, 52, "DC Comics")

	root := t.TempDir()
	for i := 1; i <= 22; i++ {
		comic(t, "", root, "Nightwing (2016)", fmt.Sprintf("Nightwing %03d.cbz", i))
	}
	comic(t, "", root, "Nightwing (2016)", "Nightwing Annual 001.cbz")
	for i := 1; i <= 3; i++ {
		comic(t, "", root, "Saga (2012)", fmt.Sprintf("Saga %03d.cbz", i))
		comic(t, "", root, "Amazing Spider Man (2018)", fmt.Sprintf("Amazing Spider Man %03d.cbz", i))
		comic(t, "<Publisher>Marvel</Publisher>", root, "Star Wars (2015)", fmt.Sprintf("Star Wars %03d.cbz", i))
		comic(t, "", root, "Aquaman", "2016", fmt.Sprintf("Aquaman_%03d.cbz", i))
		comic(t, "", root, "Aquaman", "TPB", fmt.Sprintf("Aquaman %03d.cbz", i))
		comic(t, "", root, "Twin (2015)", fmt.Sprintf("Twin %03d.cbz", i))
	}
	french := filepath.Join(t.TempDir(), "BD")
	comic(t, "", french, "Saga (2012) (French)", "Saga T01.cbz")

	st, err := store.NewStore(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := server.ScanLibrary([]string{root, french}, st, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	w := enrichment.NewWorker(st, site.Client(t))
	w.Start()
	defer w.Stop()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		n, err := st.CountSeriesNotLookedUp()
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d series still to look up", n)
		}
	}
	want := map[string]int{"Saga (2012)": saga, "Nightwing (2016)": night, "Amazing Spider Man (2018)": spidey, "Star Wars (2015)": wars,
		"Twin (2015)": 0, "Saga (2012) (French)": 0, "2016": aqua, "TPB": 0}
	all, err := st.ListSeries()
	if err != nil || len(all) != len(want) {
		t.Fatalf("%d series, %v", len(all), err)
	}
	for _, s := range all {
		got := 0
		if e, err := st.GetSeriesEnrichment(s.ID); err == nil {
			got = e.VolumeID
		}
		if id, ok := want[filepath.Base(s.FolderPath)]; !ok || got != id {
			t.Errorf("%s (%s): matched to %d, want %d", filepath.Base(s.FolderPath), s.Name, got, id)
		}
	}
}

package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
)

// Task 129: SpinRack before 1.3 locks series by their publisher's exact name, so
// a series keeps the one it had, and the usual spelling comes beside it.
func TestPublishersKeepTheNameTheyAreLockedBy(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	for dir, publisher := range map[string]string{
		"Naruto (1999)": "VIZ Media", "Bleach (2001)": "Viz", "Saga (2012)": "Image", "Tank Girl (2010)": "Titan",
	} {
		writeZipOf(t, filepath.Join(root, dir, dir[:4]+" 001.cbz"), "1.jpg", []byte("not a picture"),
			"ComicInfo.xml", []byte("<ComicInfo><Publisher>"+publisher+"</Publisher></ComicInfo>"))
	}
	mustScan(t, srv, root)

	type list []struct{ ID, Publisher string }
	names := func(l list) map[string]string {
		out := map[string]string{}
		for _, s := range l {
			out[s.ID] = s.Publisher
		}
		return out
	}
	want := map[string]string{"naruto-1999": "VIZ Media", "bleach-2001": "Viz", "saga-2012": "Image Comics", "tank-girl-2010": "Titan"}

	var sync struct {
		Series         list
		PublisherNames map[string]string `json:"publisher_names"`
	}
	call(t, srv, "GET", "/sync?since=0", "", &sync)
	if got := names(sync.Series); !reflect.DeepEqual(got, want) {
		t.Errorf("sync: %v", got)
	}
	usual := map[string]string{"VIZ Media": "Viz", "Titan": "Titan Comics"}
	if !reflect.DeepEqual(sync.PublisherNames, usual) {
		t.Errorf("usual names: %v", sync.PublisherNames)
	}
	// Nothing changed since, and the names come all the same.
	call(t, srv, "GET", fmt.Sprintf("/sync?since=%d", syncedLongAfter(t, srv)), "", &sync)
	if len(sync.Series) != 0 || !reflect.DeepEqual(sync.PublisherNames, usual) {
		t.Errorf("later: %v %v", sync.Series, sync.PublisherNames)
	}

	var all list
	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, httptest.NewRequest("GET", "/library", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil {
		t.Fatalf("%v %s", err, rec.Body)
	}
	if got := names(all); !reflect.DeepEqual(got, want) {
		t.Errorf("library: %v", got)
	}
	// Asked for by either spelling, both are found.
	for _, q := range []string{"Viz", "VIZ+Media"} {
		var some list
		call(t, srv, "GET", "/library?publisher="+q, "", &some)
		if got := names(some); len(got) != 2 || got["naruto-1999"] == "" || got["bleach-2001"] == "" {
			t.Errorf("publisher %s: %v", q, got)
		}
	}
}

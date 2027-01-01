package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// sameIDs is a small library with the ids that its comics have had since the first
// LCS, written out: reading places, matches and downloads hang on them. They are
// the same on a Mac, Linux and Windows, and may never change.
var sameIDs = map[string]string{
	"Loose 001.cbz":                   "TG9vc2UgMDAxLmNieg",
	"Saga/Saga 001.cbz":               "U2FnYS9TYWdhIDAwMS5jYno",
	"DC/Batman (2016)/Batman 001.cbz": "REMvQmF0bWFuICgyMDE2KS9CYXRtYW4gMDAxLmNieg",
	"Naruto/Volume 1/Naruto 001.cbz":  "TmFydXRvL1ZvbHVtZSAxL05hcnV0byAwMDEuY2J6",
	"Astérix/Astérix 01.cbz":          "QXN0w6lyaXgvQXN0w6lyaXggMDEuY2J6",
	"ナルト/ナルト 01.cbz":                  "44OK44Or44OIL-ODiuODq-ODiCAwMS5jYno",
}

var sameSeriesIDs = []string{"566b933e9c", "ast-rix", "dc--batman-2016", "loose", "naruto", "saga"}

// A scan of real folders gives those ids, and each of them opens its comic.
func TestTheSameLibraryHasTheSameIDsEverywhere(t *testing.T) {
	root := t.TempDir()
	for rel := range sameIDs {
		addComics(t, root, filepath.FromSlash(rel))
	}
	srv := newTestServer(t)
	srv.ComicDirs = []string{root}
	check := func() {
		t.Helper()
		var got int
		var series []string
		all, err := srv.Store.ListSeries()
		if err != nil {
			t.Fatal(err)
		}
		for _, sr := range all {
			series = append(series, sr.ID)
			if strings.Contains(sr.CoverPath, `\`) {
				t.Errorf("series %s has the cover %s", sr.ID, sr.CoverPath)
			}
			issues, err := srv.Store.ListIssues(sr.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, iss := range issues {
				got++
				known := false
				for rel, id := range sameIDs {
					known = known || id == iss.ID && filepath.Base(filepath.FromSlash(rel)) == iss.Filename
				}
				if !known {
					path, _ := idToPath(iss.ID)
					t.Errorf("%s has another id: %s (%s)", iss.Filename, iss.ID, path)
				}
			}
		}
		if slices.Sort(series); !slices.Equal(series, sameSeriesIDs) {
			t.Errorf("series %q", series)
		}
		if got != len(sameIDs) {
			t.Errorf("%d comics, want %d", got, len(sameIDs))
		}
	}
	mustScan(t, srv, root)
	check()
	mustScan(t, srv, root) // and a second one changes nothing
	check()

	t.Cleanup(func() { // Windows deletes no file that is open
		archiveMu.Lock()
		defer archiveMu.Unlock()
		for path, c := range archiveCache {
			if strings.HasPrefix(path, root) {
				delete(archiveCache, path)
				c.dropped = true
				c.timer.Stop()
				c.ahead.close()
				c.reader.Close()
			}
		}
	})
	h := srv.NewRouter()
	for rel, id := range sameIDs {
		for _, path := range []string{"/pages/0", "/info", "/cover"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/comics/"+id+path, nil))
			if w.Code != 200 {
				t.Errorf("%s of %s: %d %s", path, rel, w.Code, w.Body)
			}
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/sync?since=0", nil))
	var sync SyncResponse
	if err := json.Unmarshal(w.Body.Bytes(), &sync); err != nil {
		t.Fatal(err)
	}
	for _, sr := range sync.Series {
		if sr.CoverURL == "" {
			t.Errorf("%s has no cover", sr.ID)
		}
	}
}

// A library that was made on one system and is opened on another: LCS looks for
// its comics where they are now and keeps what it knows by id.
func TestALibraryMovesBetweenSystems(t *testing.T) {
	was, now := t.TempDir(), t.TempDir()
	for _, root := range []string{was, now} {
		for rel := range sameIDs {
			addComics(t, root, filepath.FromSlash(rel))
		}
	}
	srv := newTestServer(t)
	mustScan(t, srv, was)
	addUserRows(t, srv.Store)
	os.RemoveAll(was)
	mustScan(t, srv, now)
	for rel, id := range sameIDs {
		if p, err := srv.Store.GetProgress(id); err != nil || p == nil || p.CurrentPage != 3 {
			t.Errorf("%s lost its place: %+v, %v", rel, p, err)
		}
		if !srv.Store.ComicExists(id) {
			t.Errorf("%s isn't listed", rel)
		}
	}
}

func TestPathToIDTakesTheSystemsOwnPaths(t *testing.T) {
	for rel, id := range sameIDs {
		if got := store.PathToID(filepath.FromSlash(rel)); got != id {
			t.Errorf("%s: %s, want %s", rel, got, id)
		}
	}
}

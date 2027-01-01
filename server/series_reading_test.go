package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func (d *testDevice) get(path string, into any) {
	d.t.Helper()
	rec := d.ask("GET", path, nil)
	if rec.Code != 200 {
		d.t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
		d.t.Fatal(err)
	}
}

func idOfSeries(t *testing.T, srv *Server, name string) string {
	t.Helper()
	all, err := srv.Store.ListSeries()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.Name == name {
			return s.ID
		}
	}
	t.Fatalf("no series %s", name)
	return ""
}

// Set on one device, a series' direction is there on the next, and in what every
// SpinRack since 1.2 asks for when it opens a comic.
func TestSeriesDirectionOnEveryDevice(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	addComics(t, root, "Akira/Akira 001.cbz", "Akira/Akira 002.cbz", "Saga/Saga 001.cbz")
	mustScan(t, srv, root)
	akira, comic := idOfSeries(t, srv, "Akira"), pathToID("Akira/Akira 002.cbz")
	mac, old, ipad := newDevice(t, srv, "mac", "reading"), newDevice(t, srv, "old", ""), newDevice(t, srv, "ipad", "reading")

	direction := func(id string) string {
		var info struct {
			D string `json:"reading_direction"`
		}
		old.get("/comics/"+id+"/info", &info)
		return info.D
	}
	if d := direction(comic); d != "" {
		t.Fatalf("starts %q", d)
	}
	mac.ok("PUT", "/library/"+akira+"/reading", map[string]any{"direction": "rtl"})
	if direction(comic) != "rtl" || direction(pathToID("Saga/Saga 001.cbz")) != "" {
		t.Error("the comic info doesn't say it, or for another series too")
	}
	if got := ipad.sync().SeriesReading; len(got) != 1 || got[0].SeriesID != akira || got[0].Direction != "rtl" || got[0].Stars != 0 {
		t.Errorf("sync = %+v", got)
	}
	if b := old.ask("GET", "/sync?since=0", nil).Body.String(); strings.Contains(b, "series_reading") || strings.Contains(b, `"ratings"`) {
		t.Error("sent to an app that didn't ask")
	}

	// An older choice that arrives later loses; a newer one wins.
	ipad.ok("PUT", "/library/"+akira+"/reading", map[string]any{"direction": "ltr", "at": time.Now().Add(-time.Hour).UnixMilli()})
	if direction(comic) != "rtl" {
		t.Error("an old choice won")
	}
	time.Sleep(2 * time.Millisecond)
	ipad.ok("PUT", "/library/"+akira+"/reading", map[string]any{"direction": ""})
	if direction(comic) != "" {
		t.Error("it can't be taken back")
	}
	if rec := mac.ask("PUT", "/library/"+akira+"/reading", map[string]any{"direction": "up"}); rec.Code != 400 {
		t.Errorf("a bad one: %d", rec.Code)
	}
}

// What the comic says itself is overruled by left to right.
func TestLeftToRightOverTheComicsOwn(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	addComics(t, root, "Akira/Akira 001.cbz")
	mustScan(t, srv, root)
	id := pathToID("Akira/Akira 001.cbz")
	info, err := srv.readComicInfo(id)
	if err != nil {
		t.Fatal(err)
	}
	info.ReadingDirection = "rtl" // as from YesAndRightToLeft; this one is in the cache
	d := newDevice(t, srv, "mac", "")
	said := func() string { return d.ask("GET", "/comics/"+id+"/info", nil).Body.String() }
	if !strings.Contains(said(), `"reading_direction":"rtl"`) {
		t.Fatal("the comic's own isn't said")
	}
	d.ok("PUT", "/library/"+idOfSeries(t, srv, "Akira")+"/reading", map[string]any{"direction": "ltr"})
	if strings.Contains(said(), "reading_direction") {
		t.Error("the comic's own still counts")
	}
}

// Stars and the direction go along when a folder is renamed, and stay when the
// series is gone for a while.
func TestSeriesReadingIsKept(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	addComic(t, root, "Akira/Akira 001.cbz", "a")
	addComic(t, root, "Akira/Akira 002.cbz", "b")
	addComic(t, root, "Saga/Saga 001.cbz", "c")
	mustScan(t, srv, root)
	d := newDevice(t, srv, "mac", "reading")
	d.ok("PUT", "/library/"+idOfSeries(t, srv, "Akira")+"/reading", map[string]any{"direction": "rtl", "stars": 4})
	d.ok("PUT", "/ratings/"+pathToID("Akira/Akira 002.cbz"), map[string]any{"stars": 5, "rated_at": time.Now().UnixMilli()})
	d.sync()
	old := idOfSeries(t, srv, "Akira")
	if rec := d.ask("PUT", "/series/"+old+"/rename-folder", map[string]any{"name": "Akira (1984)"}); rec.Code >= 300 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	all, _ := srv.Store.ListSeries()
	i := slices.IndexFunc(all, func(s store.Series) bool { return strings.HasPrefix(filepath.Base(s.FolderPath), "Akira") })
	if all[i].ID == old {
		t.Fatal("the id is the same")
	}
	now := d.sync()
	if r := now.SeriesReading; len(r) != 1 || r[0].SeriesID != all[i].ID || r[0].Stars != 4 || r[0].Direction != "rtl" {
		t.Errorf("after the rename: %+v", r)
	}
	if r := now.Ratings; len(r) != 1 || r[0].ComicID != pathToID("Akira (1984)/Akira 002.cbz") || r[0].Stars != 5 {
		t.Errorf("after the rename: %+v", r)
	}
	// A device that still has the old id.
	d.ok("PUT", "/library/"+old+"/reading", map[string]any{"stars": 2})
	if r := d.sync().SeriesReading; len(r) != 1 || r[0].SeriesID != all[i].ID || r[0].Stars != 2 {
		t.Errorf("under the old id: %+v", r)
	}
	if err := srv.Store.RemoveSeries([]string{all[i].ID}, time.Now()); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	d.since = 0
	if r := d.sync(); len(r.SeriesReading) != 1 || r.SeriesReading[0].Stars != 2 || len(r.Ratings) != 1 {
		t.Errorf("after it came back: %+v %+v", r.SeriesReading, r.Ratings)
	}
}

func TestHiddenSeriesReadingIsntSent(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	addComics(t, root, "Akira/Akira 001.cbz", "Saga/Saga 001.cbz")
	mustScan(t, srv, root)
	d := newDevice(t, srv, "mac", "reading")
	akira := idOfSeries(t, srv, "Akira")
	d.ok("PUT", "/library/"+akira+"/reading", map[string]any{"stars": 4})
	d.ok("PUT", "/ratings/"+pathToID("Akira/Akira 001.cbz"), map[string]any{"stars": 5, "rated_at": time.Now().UnixMilli()})
	d.ok("PUT", "/library/hidden", map[string]any{"series_ids": []string{akira}, "hidden": true})
	d.since = 0
	if r := d.sync(); len(r.SeriesReading)+len(r.Ratings) != 0 {
		t.Errorf("%+v %+v", r.SeriesReading, r.Ratings)
	}
	d.ok("PUT", "/library/hidden", map[string]any{"series_ids": []string{akira}, "hidden": false})
	if r := d.sync(); len(r.SeriesReading) != 1 || len(r.Ratings) != 1 {
		t.Errorf("shown again: %+v %+v", r.SeriesReading, r.Ratings)
	}
}

func TestComicStars(t *testing.T) {
	srv := newTestServer(t)
	d := newDevice(t, srv, "mac", "reading")
	now := time.Now().UnixMilli()
	for _, c := range []struct {
		stars int
		at    int64
		want  int
	}{{4, now - 50, 204}, {2, now - 90, 409}, {0, now - 10, 204}, {6, now, 400}, {3, 0, 400}} {
		if rec := d.ask("PUT", "/ratings/abc", map[string]any{"stars": c.stars, "rated_at": c.at}); rec.Code != c.want {
			t.Errorf("%+v: %d", c, rec.Code)
		}
	}
	if r := d.sync().Ratings; len(r) != 1 || r[0].Stars != 0 {
		t.Errorf("%+v", r) // a device has to hear that they are gone
	}
}

// A new device starts with what was chosen; one that was here keeps what it had.
func TestStartingSettings(t *testing.T) {
	srv := newTestServer(t)
	srv.deviceGo = func(f func()) { f() }
	var rs store.ReaderSettings
	here := newDevice(t, srv, "here", "")
	here.get("/settings", &rs)
	if rs.PageFit != "fitScreen" {
		t.Fatalf("%+v", rs)
	}
	now := time.Now()
	if err := srv.Store.TouchDevice(store.SeenDevice{ID: "here", FirstSeen: now, LastSeen: now}); err != nil {
		t.Fatal(err)
	}
	mac := newDevice(t, srv, "mac", "")
	mac.ok("PUT", "/settings/starting", map[string]string{"page_fit": "fitWidth", "reading_direction": "rtl", "page_animation": ""})
	var chosen map[string]string
	mac.get("/settings/starting", &chosen)
	if len(chosen) != 2 || chosen["page_fit"] != "fitWidth" {
		t.Errorf("chosen = %v", chosen)
	}
	for id, want := range map[string]string{"here": "fitScreen ltr", "mac": "fitScreen ltr", "new": "fitWidth rtl"} {
		newDevice(t, srv, id, "").get("/settings", &rs)
		if got := rs.PageFit + " " + rs.ReadingDirection; got != want || rs.DeviceID != id || !rs.TapZones || rs.ReadingMode != "page" {
			t.Errorf("%s starts with %+v", id, rs)
		}
	}
	for _, bad := range []map[string]string{{"page_animation": "curl"}, {"zoom_mode": "panels"}} {
		if rec := mac.ask("PUT", "/settings/starting", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: %d", bad, rec.Code)
		}
	}
}

// Typed on an iPad without a connection, and sent after someone typed on the Mac.
func TestOldEditDoesntReplaceANewerOne(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	addComics(t, root, "Saga/Saga 001.cbz")
	mustScan(t, srv, root)
	saga, comic := idOfSeries(t, srv, "Saga"), pathToID("Saga/Saga 001.cbz")
	mac, ipad := newDevice(t, srv, "mac", ""), newDevice(t, srv, "ipad", "reading")
	anHourAgo := time.Now().Add(-time.Hour).UnixMilli()

	kept := func(path string, body map[string]any) string {
		t.Helper()
		rec := ipad.ask("PATCH", path, body)
		if rec.Code == 204 {
			return ""
		}
		var said struct {
			Kept []string `json:"kept_newer"`
		}
		json.Unmarshal(rec.Body.Bytes(), &said)
		return fmt.Sprint(rec.Code, " ", strings.Join(said.Kept, ","))
	}
	mac.ok("PATCH", "/series/"+saga+"/metadata", map[string]any{"description": "from the Mac", "writer": "Mac"})
	mac.ok("PATCH", "/comics/"+comic+"/metadata", map[string]any{"title": "from the Mac", "inker": "Mac"})
	if got := kept("/series/"+saga+"/metadata", map[string]any{"description": "old", "publisher": "Image", "edited_at": anHourAgo}); got != "200 description" {
		t.Errorf("series: %q", got)
	}
	if got := kept("/comics/"+comic+"/metadata", map[string]any{"title": "old", "summary": "typed away", "inker": "old", "edited_at": anHourAgo}); got != "200 inker,title" {
		t.Errorf("comic: %q", got)
	}
	// Sent again because the answer was lost: nobody typed since, so nothing to say.
	if got := kept("/comics/"+comic+"/metadata", map[string]any{"summary": "typed away", "edited_at": anHourAgo}); got != "" {
		t.Errorf("sent again: %q", got)
	}
	if got := kept("/comics/"+comic+"/metadata", map[string]any{"title": "old", "edited_at": anHourAgo}); got != "200 title" {
		t.Errorf("all of it older: %q", got)
	}
	var s struct {
		Description, Writer, Publisher string
		Issues                         []struct{ Title, Summary string }
	}
	mac.get("/library/"+saga, &s)
	if s.Description != "from the Mac" || !strings.HasPrefix(s.Publisher, "Image") || s.Writer != "Mac" || s.Issues[0].Title != "from the Mac" {
		t.Errorf("%+v", s)
	}
	// The iPad's own later edit wins, also with a clock that is a day behind.
	ipad.ahead = -24 * time.Hour
	if got := kept("/comics/"+comic+"/metadata", map[string]any{"title": "newest", "edited_at": time.Now().Add(-24 * time.Hour).UnixMilli()}); got != "" {
		t.Errorf("the newest: %q", got)
	}
	ipad.ahead = 0
	// An app that doesn't say when types now, as always.
	if rec := mac.ask("PATCH", "/comics/"+comic+"/metadata", map[string]any{"title": "no time"}); rec.Code != 204 {
		t.Errorf("%d", rec.Code)
	}
	// Handing a detail back counts too.
	mac.ok("POST", "/comics/"+comic+"/metadata/reset", map[string]any{"fields": []string{"title"}})
	if got := kept("/comics/"+comic+"/metadata", map[string]any{"title": "old", "edited_at": anHourAgo}); got != "200 title" {
		t.Errorf("after handing back: %q", got)
	}
}

// A list of comics from several series, made on one device, is on the next with
// its order, its place, and what the library doesn't have right now.
func TestMixedReadingListOnEveryDevice(t *testing.T) {
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Bone/Bone 004.cbz", "b")
	addComic(t, root, "Akira/Akira 001.cbz", "c")
	mustScan(t, srv, root)
	saga, bone, akira := pathToID("Saga/Saga 001.cbz"), pathToID("Bone/Bone 004.cbz"), pathToID("Akira/Akira 001.cbz")
	ipad, iphone, old := newDevice(t, srv, "ipad", "reading"), newDevice(t, srv, "iphone", "reading"), newDevice(t, srv, "old", "")
	put := func(d *testDevice, body map[string]any) { t.Helper(); d.ok("PUT", "/arcs/l_1", body) }

	put(ipad, map[string]any{"name": "Summer", "issue_ids": []string{bone, saga, akira}, "position": 2})
	list := func(d *testDevice) ArcResponse {
		t.Helper()
		for _, a := range d.sync().Arcs {
			if a.ID == "l_1" {
				return a
			}
		}
		t.Fatalf("%s has no list", d.id)
		return ArcResponse{}
	}
	if a := list(iphone); a.Name != "Summer" || a.Position != 2 || a.Source != "user" || !slices.Equal(a.IssueIDs, []string{bone, saga, akira}) {
		t.Errorf("%+v", a)
	}
	list(old)
	// An app that knows nothing of places adds a name and leaves the place.
	put(old, map[string]any{"name": "Winter", "issue_ids": []string{bone, saga, akira}})
	if a := list(iphone); a.Name != "Winter" || a.Position != 2 {
		t.Errorf("%+v", a)
	}
	put(iphone, map[string]any{"name": "Winter", "issue_ids": []string{bone, saga, akira}, "position": 0})
	if a := list(ipad); a.Position != 0 {
		t.Errorf("moved to the front: %+v", a)
	}
	// The comic leaves the library and comes back: its place in the list stays.
	if err := srv.Store.RemoveSeries([]string{idOfSeries(t, srv, "Saga")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	newcomer := newDevice(t, srv, "newcomer", "reading")
	if !slices.Equal(newcomer.arcs["l_1"], []string{bone, saga, akira}) {
		t.Errorf("a new device has %v", newcomer.arcs)
	}
}

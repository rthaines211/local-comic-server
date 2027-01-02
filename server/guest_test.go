package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// ownersOnly are the routes without a change that a guest doesn't get: about
// the owner's reading and devices, the Mac's disks, and running LCS.
var ownersOnly = []string{
	"GET /settings/starting",
	"GET /library/{id}/recap",
	"GET /series/{id}/details",
	"GET /library/why", "GET /library/arrived", "GET /library/duplicates", "GET /library/storage", "GET /library/copies", "GET /library/hidden",
	"GET /library/check",
	"GET /library/missing", "GET /library/table", "GET /stats/table", "GET /imports/places", "GET /comics/{id}/people",
	"GET /page-flags",
	"GET /stats/summary",
	"GET /stats/history",
	"GET /stats/year",
	"GET /rename-templates",
	"GET /renames/last",
	"GET /enrichment/status",
	"GET /enrichment/pending",
	"GET /integration/file-state",
	"GET /remote/events",
	"GET /devices/seen",
	"GET /devices/code",
	"GET /lending",
	"GET /now",
	"GET /kosync/healthcheck",
	"GET /kosync/users/auth",
	"GET /kosync/syncs/progress/{document}",
}

func TestEveryRouteSaysWhetherGuestsGetIt(t *testing.T) {
	registered := map[string]bool{}
	for _, rt := range (&Server{}).routes() {
		registered[rt.pattern] = true
		if !strings.HasPrefix(rt.pattern, "GET ") {
			continue
		}
		if slices.Contains(guestReads, rt.pattern) == slices.Contains(ownersOnly, rt.pattern) {
			t.Errorf("%q has to be in guestReads (guest.go) or in ownersOnly here, and not in both", rt.pattern)
		}
	}
	for _, p := range append(slices.Clone(guestReads), ownersOnly...) {
		if !registered[p] {
			t.Errorf("%q is no route", p)
		}
	}
}

func guestServer(t *testing.T) (srv *Server, comic string) {
	t.Helper()
	srv, root := setupLibraryTest(t)
	if err := os.RemoveAll(filepath.Join(root, "Batman (2016)")); err != nil {
		t.Fatal(err)
	}
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, admin.NewScanState()); err != nil {
		t.Fatal(err)
	}
	srv.AuthOff, srv.guesses = false, newGuessGuard()
	srv.Password, srv.GuestPassword = "full", "guest"
	adm, err := admin.New(srv.Store, srv.Cache, srv.ComicDirs, srv.CoverDir, "", 8081, nil, admin.NewScanState())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("comic_dirs:\n  - "+root+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if adm.Config, err = config.Load(path); err != nil {
		t.Fatal(err)
	}
	srv.Admin = adm
	return srv, pathToID("X-Men/X-Men 001.cbz")
}

func askAs(srv *Server, method, path, pass, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.SetBasicAuth("spinrack", pass)
	r.Header.Set("X-Device-ID", "ipad-of-"+pass)
	w := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(w, r)
	return w
}

func TestGuestsReadAndChangeNothing(t *testing.T) {
	srv, comic := guestServer(t)
	if w := askAs(srv, "PUT", "/reading/"+comic, "full", `{"current_page":0,"total_pages":1}`); w.Code != 200 {
		t.Fatalf("the owner's place: %d %s", w.Code, w.Body)
	}
	before, err := srv.Store.GetProgress(comic)
	if err != nil || before == nil {
		t.Fatal(before, err)
	}

	for _, path := range []string{"/", "/browse", "/library", "/sync", "/comics/" + comic + "/info",
		"/comics/" + comic + "/pages/0", "/comics/" + comic + "/pages/0/thumbnail", "/comics/" + comic + "/cover",
		"/comics/" + comic + "/download", "/queues", "/collections", "/settings", "/opds", "/library/refresh/status"} {
		if w := askAs(srv, "GET", path, "guest", ""); w.Code != 200 {
			t.Errorf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}

	// Every change there is, the admin site's and API's too.
	changes := 0
	for _, ri := range RouteRegistry {
		if ri.Method == "GET" || strings.HasPrefix(ri.Path, kosyncPrefix) || ri.Path == connectPath { // these look at no password here
			continue
		}
		changes++
		path := strings.NewReplacer("{id}", comic, "{num}", "0", "{token}", "x", "{seriesId}", "x").Replace(ri.Path)
		w := askAs(srv, ri.Method, path, "guest", `{"current_page":1,"total_pages":5,"name":"x"}`)
		if w.Code != 405 || !strings.Contains(w.Body.String(), "guest password") {
			t.Errorf("%s %s: %d %s", ri.Method, path, w.Code, w.Body)
		}
	}
	if changes < 60 {
		t.Errorf("only %d changes tried", changes)
	}
	for _, path := range []string{"/_admin/", "/_admin/config", "/admin/logs", "/admin/dirs", "/review", "/stats/history", "/now", "/devices/seen", "/library/why?path=/etc"} {
		if w := askAs(srv, "GET", path, "guest", ""); w.Code != 403 {
			t.Errorf("GET %s: %d, want 403", path, w.Code)
		}
		if w := askAs(srv, "GET", path, "full", ""); w.Code == 403 {
			t.Errorf("GET %s refused with the full password", path)
		}
	}
	if w := askAs(srv, "GET", "/nowhere", "guest", ""); w.Code != 404 {
		t.Errorf("no such page: %d", w.Code)
	}
	if w := askAs(srv, "GET", "/library", "other", ""); w.Code != 401 {
		t.Errorf("a wrong password: %d", w.Code)
	}
	p, err := srv.Store.GetProgress(comic)
	if err != nil || p == nil || fmt.Sprint(*p) != fmt.Sprint(*before) {
		t.Errorf("the owner's place is now %+v, was %+v, %v", p, before, err)
	}
	srv.GuestPassword = "" // turned off, and no password is not the guest's
	for _, pass := range []string{"guest", ""} {
		if w := askAs(srv, "GET", "/library", pass, ""); w.Code != 401 {
			t.Errorf("without a guest password, %q gives %d", pass, w.Code)
		}
	}
}

func TestGuestsKeepTheirPlacesAndDontSeeTheOwners(t *testing.T) {
	srv, comic := guestServer(t)
	readAt := int64(1700000000000)
	if err := srv.Store.UpsertProgress(store.Progress{ComicID: comic, CurrentPage: 5, TotalPages: 5, ReadAt: &readAt}); err != nil {
		t.Fatal(err)
	}
	sync := func(pass string) (out SyncResponse) {
		if err := json.Unmarshal(askAs(srv, "GET", "/sync", pass, "").Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	owner, guest := sync("full"), sync("guest")
	if len(owner.Progress) != 1 || owner.Series[0].Issues[0].Status != "completed" {
		t.Errorf("the owner gets %+v", owner)
	}
	if guest.Progress == nil || len(guest.Progress) != 0 || guest.Series[0].Issues[0].Status != "unread" {
		t.Errorf("a guest gets %+v", guest)
	}
	// Or SpinRack would drop the guest's own place.
	if !slices.Contains(guest.ProgressIDs, comic) {
		t.Errorf("progress_ids %v without %s", guest.ProgressIDs, comic)
	}
	for _, path := range []string{"/library", "/library/" + owner.Series[0].ID} {
		if b := askAs(srv, "GET", path, "guest", "").Body.String(); !strings.Contains(b, `"read_count":0`) {
			t.Errorf("GET %s: %s", path, b)
		}
		if b := askAs(srv, "GET", path, "full", "").Body.String(); !strings.Contains(b, `"read_count":1`) {
			t.Errorf("GET %s for the owner: %s", path, b)
		}
	}
	if b := askAs(srv, "GET", "/opds/series/"+owner.Series[0].ID, "guest", "").Body.String(); strings.Contains(b, "lastRead") {
		t.Errorf("OPDS: %s", b)
	}
}

// Someone with the guest password must not get to try the full one at full
// speed.
func TestAGuestCantGuessTheFullPassword(t *testing.T) {
	g := newGuessing()
	me := []string{"X-Device-ID", "ipad"}
	g.want(t, 200, "10.0.0.5", "guest", me...)
	for i := range freeGuesses {
		g.want(t, 401, "10.0.0.5", fmt.Sprint("guess", i), me...)
	}
	g.want(t, 429, "10.0.0.5", "right", me...)
	g.want(t, 200, "10.0.0.5", "guest", me...) // reading goes on
}

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// notLent are the routes that other guests get and a visitor doesn't.
var notLent = []string{
	"GET /sources",
	"GET /smart-filters/{id}/series",
	"GET /creators", "GET /creators/lookup", "GET /creators/volumes/{id}", "GET /creators/{personId}",
	"GET /opds/next-up", "GET /opds/queues", "GET /opds/queues/{id}", "GET /opds/arcs", "GET /opds/arcs/{id}",
}

func TestEveryGuestRouteSaysWhatIsLent(t *testing.T) {
	for _, p := range guestReads {
		if (lentReads[p] != 0) == slices.Contains(notLent, p) {
			t.Errorf("%q has to be in lentReads (lending.go) or in notLent here, and not in both", p)
		}
	}
	for p := range lentReads {
		if !slices.Contains(guestReads, p) {
			t.Errorf("%q isn't for guests at all", p)
		}
	}
}

type lendingTest struct {
	*Server
	t                                      *testing.T
	root                                   string
	bone, boneAnnual, secret, secretAnnual string // series
	comic, annual, hers, hersAnnual        string // comics
	lent, private                          int    // collections
}

// All that isn't lent has "zz" in its name.
func lendingServer(t *testing.T) *lendingTest {
	t.Helper()
	srv, _ := guestServer(t)
	root := srv.chosenDirs()[0]
	l := &lendingTest{Server: srv, t: t, root: root}
	if err := os.RemoveAll(filepath.Join(root, "X-Men")); err != nil {
		t.Fatal(err)
	}
	addComics(t, root, "Bone/Bone 001.cbz", "Bone Extra/Bone Extra 001.cbz",
		"Zzyx/Zzyx 001.cbz", "Zzyx Extra/Zzyx Extra 001.cbz")
	if err := os.WriteFile(filepath.Join(root, "Zzyx", "Zzyx 002.cbz"), []byte("no comic"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	comics := map[string]string{}
	for _, name := range []string{"Bone", "Bone Extra", "Zzyx", "Zzyx Extra"} {
		comics[name] = pathToID(name + "/" + name + " 001.cbz")
	}
	l.comic, l.annual, l.hers, l.hersAnnual = comics["Bone"], comics["Bone Extra"], comics["Zzyx"], comics["Zzyx Extra"]
	for id, into := range map[string]*string{l.comic: &l.bone, l.annual: &l.boneAnnual, l.hers: &l.secret, l.hersAnnual: &l.secretAnnual} {
		var err error
		if *into, err = srv.Store.SeriesIDForComic(id); err != nil {
			t.Fatal(err)
		}
	}
	for a, p := range map[string]string{l.boneAnnual: l.bone, l.secretAnnual: l.secret} {
		if err := srv.Store.SetAnnualParent(a, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`UPDATE series SET writer = 'Zzwriter', penciller = 'Zzpen', publisher = 'Zzpub', year = 1931 WHERE folder_path LIKE '%Zzyx%'`,
		`UPDATE series SET writer = 'Jeff Smith', publisher = 'Cartoon Books', year = 1991 WHERE folder_path LIKE '%Bone%'`,
	} {
		if _, err := srv.Store.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	collect := func(name, series string) int {
		id, err := srv.Store.CreateCollection(name, "bookmark", "#fff")
		if err == nil {
			err = srv.Store.AddSeriesToCollection(int(id), series)
		}
		if err != nil {
			t.Fatal(err)
		}
		return int(id)
	}
	// LCS thinks that what is lent may belong in another series.
	if _, err := srv.Store.DB().Exec(`INSERT INTO series_annuals (annual_id, suggest_id, set_by) VALUES (?, ?, 'auto')`, l.bone, l.secret); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/library/" + l.bone, "/library/refresh/status", "/sync"} {
		if b := askAs(srv, "GET", path, "full", "").Body.String(); !strings.Contains(b, "Zzyx") {
			t.Fatalf("the owner's %s doesn't have what the tests look for: %s", path, b)
		}
	}
	l.private, l.lent = collect("Zz mine", l.secret), collect("For Sam", l.bone)
	both := `["` + l.bone + `","` + l.secret + `"]`
	for _, ask := range [][3]string{
		{"PUT", "/queues/q1", `{"name":"Zz queue","series_ids":` + both + `}`},
		{"PUT", "/arcs/a1", `{"name":"Zz arc","issue_ids":["` + l.comic + `","` + l.hers + `"]}`},
		{"POST", "/smart-filters", `{"name":"Zz list","conditions":[{"field":"publisher","op":"eq","value":"Zzpub"}]}`},
		{"PUT", "/reading/" + l.hers, `{"current_page":0,"total_pages":9}`},
		{"PUT", "/reading/" + l.comic, `{"current_page":0,"total_pages":9}`},
	} {
		if w := askAs(srv, ask[0], ask[1], "full", ask[2]); w.Code >= 300 {
			t.Fatalf("%s %s: %d %s", ask[0], ask[1], w.Code, w.Body)
		}
	}
	srv.deviceGo = func(f func()) { f() }
	if err := srv.UseDeviceKeys(filepath.Join(t.TempDir(), "device_keys.json")); err != nil {
		t.Fatal(err)
	}
	return l
}

func (l *lendingTest) lend(collection int) (id, key string) {
	l.t.Helper()
	w := askAs(l.Server, "POST", "/lending", "full", fmt.Sprintf(`{"collection_id":%d,"url":"192.168.1.5:8081"}`, collection))
	var out struct{ ID, Key, SVG, Collection string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !strings.HasPrefix(out.Key, "lcs-") || !strings.HasPrefix(out.SVG, "<svg") {
		l.t.Fatalf("%d %s", w.Code, w.Body)
	}
	return out.ID, out.Key
}

func (l *lendingTest) get(key, path string) *httptest.ResponseRecorder {
	return askAs(l.Server, "GET", path, key, "")
}

func (l *lendingTest) lendings() (out []lending) {
	l.t.Helper()
	w := l.get("full", "/lending")
	var got struct{ Lendings []lending }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
		l.t.Fatal(w.Code, w.Body, err)
	}
	return got.Lendings
}

func TestAVisitorReadsWhatIsLent(t *testing.T) {
	l := lendingServer(t)
	_, key := l.lend(l.lent)
	for path, want := range map[string]string{
		"/": "1 series", "/browse": "Bone", "/library": "Bone", "/library/" + l.bone: l.annual, "/library/" + l.bone + "/cover": "",
		"/search?q=bone": l.annual, "/collections": "For Sam", "/facets/publisher": "Cartoon Books", "/queues": "[]", "/smart-filters": "[]",
		"/settings": "", "/presets": "", "/reading": "in_progress", "/library/refresh/status": "is_scanning",
		"/comics/" + l.comic + "/info": "", "/comics/" + l.comic + "/pages/0": "", "/comics/" + l.comic + "/pages/0/thumbnail": "",
		"/comics/" + l.comic + "/cover": "", "/comics/" + l.comic + "/download": "", "/comics/" + l.comic + "/manifest": "",
		"/comics/" + l.annual + "/pages/0": "", "/opds": "Collections", "/opds/series": "Bone", "/opds/series/" + l.bone: l.comic,
		"/opds/recent": "Bone", "/opds/search?q=bone": "Bone", "/opds/search/issues?q=bone+1": l.comic, "/opds/collections": "For Sam",
		"/opds/collections/" + strconv.Itoa(l.lent): "Bone", "/opds/writers": "Jeff Smith", "/opds/publishers?name=Cartoon+Books": "Bone",
		"/opds/download/" + l.comic: "",
	} {
		if w := l.get(key, path); w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("GET %s: %d, want %q in %.300s", path, w.Code, want, w.Body)
		} else if strings.Contains(w.Body.String(), "Zzyx") || strings.Contains(w.Body.String(), l.secret) {
			t.Errorf("GET %s names what isn't lent: %.300s", path, w.Body)
		}
	}
	var got SyncResponse
	if err := json.Unmarshal(l.get(key, "/sync?with=lists,moved,bookmarks").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Series) != 1 || len(got.Series[0].Issues) != 2 || !slices.Equal(got.SeriesIDs, []string{l.bone}) {
		t.Errorf("series: %+v", got)
	}
	slices.Sort(got.ProgressIDs)
	if want := slices.Sorted(slices.Values([]string{l.comic, l.annual})); !slices.Equal(got.ProgressIDs, want) || len(got.Progress) != 0 {
		t.Errorf("places: %v %v", got.ProgressIDs, got.Progress)
	}
	if got.Queues == nil || got.QueueIDs == nil || got.Arcs == nil || got.ArcIDs == nil {
		t.Error("a list is missing: SpinRack would keep what it has")
	}
	if got.Lists == nil || len(got.Lists.Collections) != 1 || len(got.Lists.SmartLists) != 0 {
		t.Errorf("lists: %+v", got.Lists)
	}
	var few SyncResponse
	if err := json.Unmarshal(l.get(key, "/sync?ids=digest").Body.Bytes(), &few); err != nil || few.Digests == nil ||
		few.Digests.Series != idDigest(got.SeriesIDs) || few.Digests.Progress != idDigest(got.ProgressIDs) || few.SeriesIDs != nil {
		t.Errorf("digests: %+v %v", few.Digests, err)
	}
}

// Every address there is, asked for what isn't lent.
func TestAVisitorNeverSeesTheRest(t *testing.T) {
	l := lendingServer(t)
	_, key := l.lend(l.lent)
	word := regexp.MustCompile(`(?i)zz`)
	own := regexp.MustCompile(`-of-lcs-\w+`) // the visitor's own device, whose name can have any letters
	look := func(path string, mayBe200 bool) {
		t.Helper()
		if strings.Contains(path, "events") {
			return // stays open; its answer is only a version
		}
		w := l.get(key, path)
		body := w.Body.String()
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "image/") {
			body := own.ReplaceAllString(body, "")
			if m := word.FindStringIndex(body); m != nil {
				t.Errorf("GET %s tells of it: …%.200s", path, body[max(0, m[0]-60):])
			}
		}
		for _, id := range []string{l.secret, l.secretAnnual, l.hers, l.hersAnnual} {
			if strings.Contains(body, id) {
				t.Errorf("GET %s names %s", path, id)
			}
		}
		if w.Code == 200 && !mayBe200 {
			t.Errorf("GET %s opens: %.200s", path, body)
		}
		if w.Code == 401 || w.Code >= 500 {
			t.Errorf("GET %s: %d %.200s", path, w.Code, body)
		}
	}
	asked := 0
	for _, ri := range RouteRegistry {
		if ri.Method != "GET" || strings.HasPrefix(ri.Path, kosyncPrefix) {
			continue
		}
		asked++
		path := strings.ReplaceAll(ri.Path, "{$}", "")
		if !strings.Contains(path, "{") {
			look(path, lentReads["GET "+ri.Path] != 0)
			continue
		}
		for _, id := range []string{l.secret, l.secretAnnual, l.hers, l.hersAnnual, strconv.Itoa(l.private), "q1", "a1", "1"} {
			at := strings.NewReplacer("{id}", id, "{comicId}", id, "{personId}", id, "{num}", "0", "{facet}", "writer", "{document}", "x").Replace(path)
			look(at, strings.Contains(path, "{facet}"))
		}
	}
	if asked < 80 {
		t.Errorf("only %d addresses tried", asked)
	}
	for _, path := range []string{
		"/library?q=z", "/library?publisher=Zzpub", "/library?writer=Zzwriter", "/library?sort=recently_read",
		"/search?q=001", "/search?q=00&limit=1", "/facets/publisher", "/facets/year", "/facets/genre", "/facets/penciller",
		"/sync?since=0&with=lists,moved,bookmarks,restore", "/sync?since=1", "/sync?ids=digest&with=lists",
		"/opds/search?q=001", "/opds/search?q=extra", "/opds/search/issues?q=001", "/opds/series?page=2", "/opds/years", "/opds/years?name=1931",
		"/opds/writers", "/opds/publishers",
	} {
		look(path, true)
	}
	// An id is a path, so there are many ways to write one.
	for _, p := range []string{"Zzyx/Zzyx 001.cbz", "Bone/../Zzyx/Zzyx 001.cbz", "./Zzyx/Zzyx 001.cbz", "Zzyx//Zzyx 001.cbz", "zzyx/zzyx 001.cbz",
		"/Zzyx/Zzyx 001.cbz", filepath.Join(l.root, "Zzyx/Zzyx 001.cbz"), "Zzyx"} {
		for _, what := range []string{"info", "pages/0", "cover", "download", "manifest", "pages/0/thumbnail", "bubbles"} {
			if w := l.get(key, "/comics/"+pathToID(p)+"/"+what); w.Code != 404 {
				t.Errorf("%s of %q: %d", what, p, w.Code)
			}
		}
	}
	for _, p := range []string{"/browse?path=", "/browse?path=Zzyx", "/browse?path=.", "/browse?x=1"} {
		if w := l.get(key, p); w.Code != 403 {
			t.Errorf("GET %s: %d %s", p, w.Code, w.Body)
		}
	}
	// HEAD is a GET without its body.
	if w := askAs(l.Server, "HEAD", "/comics/"+l.hers+"/download", key, ""); w.Code != 404 {
		t.Errorf("HEAD: %d", w.Code)
	}
}

func TestAVisitorChangesNothing(t *testing.T) {
	l := lendingServer(t)
	id, key := l.lend(l.lent)
	for _, ri := range RouteRegistry {
		if ri.Method == "GET" || strings.HasPrefix(ri.Path, kosyncPrefix) || ri.Path == connectPath {
			continue
		}
		at := strings.NewReplacer("{id}", l.comic, "{num}", "0", "{token}", "x", "{seriesId}", l.bone).Replace(ri.Path)
		if w := askAs(l.Server, ri.Method, at, key, `{"collection_id":1}`); w.Code != 405 {
			t.Errorf("%s %s: %d %s", ri.Method, at, w.Code, w.Body)
		}
	}
	for _, pass := range []string{key, "guest"} {
		wantCode(t, "making one", askAs(l.Server, "POST", "/lending", pass, `{"collection_id":1}`), 405)
		wantCode(t, "ending one", askAs(l.Server, "DELETE", "/lending/"+id, pass, ""), 405)
		wantCode(t, "listing them", l.get(pass, "/lending"), 403)
	}
	_, device := makeKeyAs(t, l.Server)
	wantCode(t, "a device with a key listing them", l.get(device, "/lending"), 403)
	wantCode(t, "and making one", askAs(l.Server, "POST", "/lending", device, `{"collection_id":1}`), 403)
}

func makeKeyAs(t *testing.T, srv *Server) (id, key string) {
	t.Helper()
	var out struct{ ID, Key string }
	if w := askAs(srv, "POST", "/devices/keys", "full", "{}"); json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Key == "" {
		t.Fatal(w.Code, w.Body)
	}
	return out.ID, out.Key
}

func TestAGuestCodeEndsByItself(t *testing.T) {
	l := lendingServer(t)
	start := time.Now()
	at := func(d time.Duration) { l.deviceKeys.now = func() time.Time { return start.Add(d) } }
	_, key := l.lend(l.lent)
	wantCode(t, "at first", l.get(key, "/library"), 200)
	if got := l.lendings(); len(got) != 1 || !got[0].Used || got[0].Collection != "For Sam" {
		t.Errorf("listed: %+v", got)
	}
	at(lentFor - time.Minute)
	wantCode(t, "a minute before", l.get(key, "/library"), 200)
	// It isn't the app's running that counts the days.
	if err := l.UseDeviceKeys(l.deviceKeys.path); err != nil {
		t.Fatal(err)
	}
	at(lentFor - time.Second)
	wantCode(t, "after a restart", l.get(key, "/comics/"+l.comic+"/pages/0"), 200)
	at(lentFor + time.Second)
	for _, path := range []string{"/library", "/comics/" + l.comic + "/pages/0", "/opds", "/sync", "/"} {
		if w := l.get(key, path); w.Code != 401 || !strings.Contains(w.Body.String(), lentEnded) {
			t.Errorf("GET %s after a week: %d %s", path, w.Code, w.Body)
		}
	}
	if got := l.lendings(); len(got) != 0 {
		t.Errorf("still listed: %+v", got)
	}
	// Nor does a clock that goes back, or a restart, let it in again.
	at(time.Hour)
	wantCode(t, "the clock set back", l.get(key, "/library"), 401)
	if err := l.UseDeviceKeys(l.deviceKeys.path); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "and a restart", l.get(key, "/library"), 401)
	// Going on asking is no guessing.
	l.guesses.note = func(_ *http.Request, _ string, _ bool, _ time.Time) { t.Error("counted as a wrong password") }
	for range 30 {
		wantCode(t, "asking on", l.get(key, "/library"), 401)
	}
	// Long after, it is out of the file, and still opens nothing.
	at(lentFor + endedStays + time.Hour)
	l.lend(l.lent)
	l.guesses.note = nil
	wantCode(t, "long after", l.get(key, "/library"), 401)
	if len(l.deviceKeys.keys) != 1 {
		t.Errorf("%d keys kept", len(l.deviceKeys.keys))
	}
}

func TestAGuestCodeNobodyUsesEnds(t *testing.T) {
	l := lendingServer(t)
	_, key := l.lend(l.lent)
	l.deviceKeys.now = func() time.Time { return time.Now().Add(keyWaits + time.Minute) }
	wantCode(t, "too late", l.get(key, "/library"), 401)
}

func TestEndingAGuestCodeEarly(t *testing.T) {
	l := lendingServer(t)
	id, key := l.lend(l.lent)
	_, other := l.lend(l.private)
	_, mine := makeKeyAs(t, l.Server)
	wantCode(t, "the visitor", asDevice(l.Server, "GET", "/library", key, "sam"), 200)
	wantCode(t, "another", asDevice(l.Server, "GET", "/library", other, "kim"), 200)
	// The owner tried the code on their own iPad, which has a key of its own.
	wantCode(t, "the owner's", asDevice(l.Server, "GET", "/library", mine, "sam"), 200)
	wantCode(t, "one device only", asDevice(l.Server, "GET", "/library", key, "friend"), 401)

	ts := httptest.NewServer(l.NewRouter())
	defer ts.Close()
	events, gone := openEvents(t, ts, key, "sam")
	nextVersion(t, events)
	wantCode(t, "end", askAs(l.Server, "DELETE", "/lending/"+id, "full", ""), 204)
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Error("what it had open stays open")
	}
	if w := asDevice(l.Server, "GET", "/library", key, "sam"); w.Code != 401 || !strings.Contains(w.Body.String(), lentEnded) {
		t.Errorf("after the end: %d %s", w.Code, w.Body)
	}
	wantCode(t, "another after that", asDevice(l.Server, "GET", "/library", other, "kim"), 200)
	wantCode(t, "the owner's after that", asDevice(l.Server, "GET", "/library", mine, "sam"), 200)
	wantCode(t, "ending it twice", askAs(l.Server, "DELETE", "/lending/"+id, "full", ""), 404)
	if err := l.UseDeviceKeys(l.deviceKeys.path); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "after a restart", asDevice(l.Server, "GET", "/library", key, "sam"), 401)
	if got := l.lendings(); len(got) != 1 || got[0].Collection != "Zz mine" || got[0].Device != "kim" {
		t.Errorf("listed: %+v", got)
	}
}

// What is lent is what the collection holds now.
func TestLendingFollowsTheCollection(t *testing.T) {
	l := lendingServer(t)
	_, key := l.lend(l.lent)
	synced := func() (ids []string) {
		t.Helper()
		var got SyncResponse
		since := time.Now().Add(time.Hour).UnixMilli() // nothing changed since
		if err := json.Unmarshal(l.get(key, fmt.Sprint("/sync?since=", since)).Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		for _, sr := range got.Series {
			ids = append(ids, sr.ID)
		}
		return ids
	}
	page := "/comics/" + l.hers + "/pages/0"
	wantCode(t, "before", l.get(key, page), 404)
	if err := l.Store.AddSeriesToCollection(l.lent, l.secret); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "added", l.get(key, page), 200)
	if got := synced(); !slices.Contains(got, l.secret) || len(got) != 2 {
		t.Errorf("a device that synced before gets %v", got)
	}
	if err := l.Store.SetSeriesHidden([]string{l.secret}, true); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "hidden", l.get(key, page), 404)
	if err := l.Store.SetSeriesHidden([]string{l.secret}, false); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.RemoveSeriesFromCollection(l.lent, l.secret); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "taken out", l.get(key, page), 404)

	// Without its collection it opens nothing. Undo brings both back.
	w := askAs(l.Server, "DELETE", fmt.Sprint("/collections/", l.lent), "full", "")
	var gone struct{ Deleted json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &gone); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "deleted", l.get(key, "/library"), 401)
	if got := l.lendings(); len(got) != 0 {
		t.Errorf("still listed: %+v", got)
	}
	wantCode(t, "undo", askAs(l.Server, "POST", "/collections/restore", "full", string(gone.Deleted)), 200)
	wantCode(t, "put back", l.get(key, "/library"), 200)
	// Another collection under the same id, as after an older copy was put back.
	if _, err := l.Store.DB().Exec(`UPDATE collections SET created_at = '2001-01-01 00:00:00' WHERE id = ?`, l.lent); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "another one", l.get(key, "/library"), 401)
}

// An LCS from before guest codes reads the same file, and knows only "keys".
func TestAnOlderLCSDoesntOpenEverythingForAVisitor(t *testing.T) {
	l := lendingServer(t)
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	_, key := l.lend(l.lent)
	wantCode(t, "used", asDevice(l.Server, "GET", "/library", key, "sam"), 200)
	b, err := os.ReadFile(l.deviceKeys.path)
	if err != nil {
		t.Fatal(err)
	}
	var old struct {
		Keys []struct{ Hash string }
	}
	if err := json.Unmarshal(b, &old); err != nil || len(old.Keys) != 0 {
		t.Errorf("among the keys: %s %v", b, err)
	}
	if s := strings.TrimPrefix(key, "lcs-"); strings.Contains(string(b), s) || strings.Contains(out.String(), s) {
		t.Error("the code itself is in the file or the log")
	}
	if strings.Contains(out.String(), "For Sam") {
		t.Error("the log says what was lent")
	}
	wantCode(t, "no such collection", askAs(l.Server, "POST", "/lending", "full", `{"collection_id":99}`), 404)
	wantCode(t, "no address", askAs(l.Server, "POST", "/lending", "full", fmt.Sprintf(`{"collection_id":%d,"url":"localhost"}`, l.lent)), 400)
	l.AuthOff = true
	wantCode(t, "without a password", askAs(l.Server, "POST", "/lending", "", fmt.Sprintf(`{"collection_id":%d}`, l.lent)), 409)
}

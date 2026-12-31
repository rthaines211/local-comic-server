package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// testDevice asks LCS what a SpinRack does, and keeps what that keeps.
type testDevice struct {
	t      *testing.T
	srv    *Server
	id     string
	with   string // what it asks for besides, "" like SpinRack before 1.4
	since  int64
	digest string
	ahead  time.Duration // how far its clock is, told only by one that sends it
	queues map[string]QueueResponse
	arcs   map[string][]string
	marks  map[string][]int
	places map[string]int
}

func newDevice(t *testing.T, srv *Server, id, with string) *testDevice {
	d := &testDevice{t: t, srv: srv, id: id, with: with,
		queues: map[string]QueueResponse{}, arcs: map[string][]string{}, marks: map[string][]int{}, places: map[string]int{}}
	d.sync()
	return d
}

func (d *testDevice) ask(method, path string, body any) *httptest.ResponseRecorder {
	d.t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	req.Header.Set("X-Device-ID", d.id)
	if d.with != "" {
		req.Header.Set("X-Device-Time", strconv.FormatInt(time.Now().Add(d.ahead).UnixMilli(), 10))
	}
	d.srv.AuthOff = true
	rec := httptest.NewRecorder()
	d.srv.NewRouter().ServeHTTP(rec, req)
	return rec
}

func (d *testDevice) ok(method, path string, body any) {
	d.t.Helper()
	if rec := d.ask(method, path, body); rec.Code >= 300 {
		d.t.Fatalf("%s: %s %s: %d %s", d.id, method, path, rec.Code, rec.Body)
	}
}

func (d *testDevice) sync() SyncResponse {
	d.t.Helper()
	path := fmt.Sprintf("/sync?since=%d", d.since)
	if d.with != "" {
		path += "&with=" + d.with + "&lists=" + d.digest
	}
	rec := d.ask("GET", path, nil)
	var resp SyncResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		d.t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), `"went_back":true`) {
		d.since = -1
		return resp
	}
	for _, q := range resp.Queues {
		d.queues[q.ID] = q
	}
	for id := range d.queues {
		if !slices.Contains(resp.QueueIDs, id) {
			delete(d.queues, id)
		}
	}
	for _, a := range resp.Arcs {
		d.arcs[a.ID] = a.IssueIDs
	}
	for id := range d.arcs {
		if !slices.Contains(resp.ArcIDs, id) {
			delete(d.arcs, id)
		}
	}
	for id, list := range resp.Bookmarks {
		d.marks[id] = nil
		for _, b := range list {
			d.marks[id] = append(d.marks[id], b.PageNum)
		}
	}
	for _, p := range resp.Progress {
		d.places[p.ComicID] = p.CurrentPage
	}
	for id := range d.places {
		if !slices.Contains(resp.ProgressIDs, id) {
			delete(d.places, id)
		}
	}
	if resp.Lists != nil {
		d.digest = resp.Lists.Digest
	}
	d.since = resp.ServerTime
	time.Sleep(3 * time.Millisecond) // the next change is after this
	return resp
}

// edit changes the queue on the device; send sends that.
func (d *testDevice) edit(id string, change func([]string) []string) func() int {
	q := d.queues[id]
	was := q
	q.SeriesIDs = change(slices.Clone(q.SeriesIDs))
	d.queues[id] = q
	body := map[string]any{"name": q.Name, "icon": q.Icon, "color": q.Color, "position": q.Position, "series_ids": q.SeriesIDs}
	if d.with != "" {
		body["base"] = was
	}
	return func() int { d.t.Helper(); return d.ask("PUT", "/queues/"+id, body).Code }
}

func add(ids ...string) func([]string) []string {
	return func(l []string) []string { return append(l, ids...) }
}

func dropping(id string) func([]string) []string {
	return func(l []string) []string { return slices.DeleteFunc(l, func(x string) bool { return x == id }) }
}

const newApp = "moved,bookmarks,lists,restore"

func wantItems(t *testing.T, d *testDevice, id string, want ...string) {
	t.Helper()
	d.sync()
	if got := d.queues[id].SeriesIDs; !slices.Equal(got, want) {
		t.Errorf("%s has %v, want %v", d.id, got, want)
	}
}

// Tasks 566 and 846: what each device changed in a list lasts, also when they were
// all offline, and with a SpinRack that sends the whole list and says no more.
func TestQueueEditsOfSeveralDevicesAllLast(t *testing.T) {
	for name, apps := range map[string][3]string{"old": {}, "new": {newApp, newApp, newApp}, "mixed": {"", newApp, ""}} {
		t.Run(name, func(t *testing.T) {
			srv := newTestServer(t)
			srv.Store.UpsertQueue(store.Queue{ID: "q", Name: "Next"}, []string{"a", "b", "c", "x"})
			d1, d2, d3 := newDevice(t, srv, "one", apps[0]), newDevice(t, srv, "two", apps[1]), newDevice(t, srv, "three", apps[2])
			s1 := d1.edit("q", add("d"))
			s2 := d2.edit("q", dropping("x"))
			s3 := d3.edit("q", add("e"))
			s3b := d3.edit("q", dropping("b"))
			for _, send := range []func() int{s1, s2, s3, s3b} {
				if c := send(); c != 200 {
					t.Fatal(c)
				}
			}
			// The answer to the last was lost: it is sent again.
			s3b()
			for _, d := range []*testDevice{d1, d2, d3} {
				wantItems(t, d, "q", "a", "c", "d", "e")
			}
			// And again after everyone has the same.
			s1, s2 = d1.edit("q", dropping("d")), d2.edit("q", add("f"))
			s2()
			s1()
			for _, d := range []*testDevice{d1, d2, d3} {
				wantItems(t, d, "q", "a", "c", "e", "f")
			}
			// One that is deleted stays deleted, whatever comes later.
			late := d2.edit("q", add("g"))
			d1.ok("DELETE", "/queues/q", nil)
			if c := late(); c != http.StatusGone {
				t.Errorf("an edit of a deleted queue: %d", c)
			}
			d2.sync()
			if len(d2.queues) != 0 {
				t.Errorf("came back: %v", d2.queues)
			}
		})
	}
}

func TestReadingOrdersOfTwoDevicesMerge(t *testing.T) {
	srv, _ := setupLibraryTest(t)
	one, two, x := pathToID("Batman (2016)/Batman 001.cbz"), pathToID("Batman (2016)/Batman 002.cbz"), pathToID("X-Men/X-Men 001.cbz")
	srv.Store.UpsertUserArc("user-1", "Mine", []string{one})
	for _, with := range []string{"", newApp} {
		srv.Store.UpsertUserArc("user-1", "Mine", []string{one})
		time.Sleep(1100 * time.Millisecond) // lists are dated by the second
		a, b := newDevice(t, srv, "a"+with, with), newDevice(t, srv, "b"+with, with)
		send := func(d *testDevice, ids ...string) {
			body := map[string]any{"name": "Mine", "issue_ids": ids}
			if with != "" {
				body["base"] = map[string]any{"name": "Mine", "issue_ids": d.arcs["user-1"]}
			}
			d.ok("PUT", "/arcs/user-1", body)
		}
		send(a, one, two)
		send(b, x, one)
		for _, d := range []*testDevice{a, b} {
			if d.sync(); !slices.Equal(d.arcs["user-1"], []string{x, one, two}) {
				t.Errorf("%q: %v", with, d.arcs)
			}
		}
	}
}

// Task 562.
func TestBookmarksReachOtherDevices(t *testing.T) {
	srv, _ := setupLibraryTest(t)
	comic := pathToID("Batman (2016)/Batman 001.cbz")
	pad, phone := newDevice(t, srv, "pad", newApp), newDevice(t, srv, "phone", newApp)
	old := newDevice(t, srv, "old", "")
	change := func(d *testDevice, page int, gone bool, at time.Time) {
		t.Helper()
		d.ok("POST", "/bookmarks", map[string]any{"items": []any{map[string]any{
			"comic_id": comic, "page_num": page, "note": "", "at": at.Add(d.ahead).UnixMilli(), "gone": gone}}})
	}
	want := func(d *testDevice, pages ...int) {
		t.Helper()
		if d.sync(); !slices.Equal(d.marks[comic], pages) {
			t.Errorf("%s: %v, want %v", d.id, d.marks[comic], pages)
		}
	}
	change(pad, 3, false, time.Now())
	want(phone, 3)
	added := time.Now()
	change(phone, 5, false, added)
	want(pad, 3, 5)
	change(pad, 3, true, time.Now())
	want(phone, 5)
	change(phone, 3, false, added.Add(-time.Minute)) // sent late, from before it was removed
	want(phone, 5)
	want(pad, 5)

	// An old one sends what it has with each page.
	page := func(d *testDevice, marks ...int) {
		t.Helper()
		var list []any
		for _, m := range marks {
			list = append(list, map[string]any{"id": "x", "page_num": m, "note": nil, "created_at": time.Now().UTC().Format("2006-01-02T15:04:05.000000Z")})
		}
		time.Sleep(2 * time.Millisecond)
		d.ok("PUT", "/reading/"+comic, map[string]any{"current_page": 1, "total_pages": 9, "bookmarks": list, "read_at": time.Now().UnixMilli()})
	}
	page(old, 7, 8)
	want(phone, 5, 7, 8)
	page(old) // sent later, without its bookmarks
	want(phone, 5, 7, 8)
	page(old, 8)
	want(phone, 5, 8)

	// A clock two days ahead doesn't win for two days.
	pad.ahead = 48 * time.Hour
	change(pad, 6, false, time.Now())
	want(phone, 5, 6, 8)
	time.Sleep(2 * time.Millisecond)
	change(phone, 6, true, time.Now())
	want(pad, 5, 8)
}

// Tasks 563 and 564.
func TestLatePlacesAndWrongClocks(t *testing.T) {
	srv, _ := setupLibraryTest(t)
	comic := pathToID("Batman (2016)/Batman 001.cbz")
	a, b := newDevice(t, srv, "a", ""), newDevice(t, srv, "b", newApp)
	place := func(d *testDevice, page int, at time.Time) int {
		return d.ask("PUT", "/reading/"+comic, map[string]any{"current_page": page, "total_pages": 20, "read_at": at.Add(d.ahead).UnixMilli()}).Code
	}
	now := time.Now()
	if c := place(a, 5, now.Add(-time.Hour)); c != 200 {
		t.Fatal(c)
	}
	a.ok("DELETE", "/reading/batch", map[string]any{"comic_ids": []string{comic}, "read_at": now.Add(-time.Minute).UnixMilli()})
	if c := place(b, 9, now.Add(-2*time.Minute)); c != 409 {
		t.Errorf("a page from before it was marked unread: %d", c)
	}
	if b.sync(); len(b.places) != 0 {
		t.Errorf("came back: %v", b.places)
	}
	if c := place(b, 2, now.Add(-30*time.Second)); c != 200 {
		t.Errorf("read again after: %d", c)
	}
	// The same through a batch.
	a.ok("DELETE", "/reading/batch", map[string]any{"comic_ids": []string{comic}, "read_at": now.UnixMilli()})
	a.ok("PUT", "/reading/batch", map[string]any{"items": []any{map[string]any{"comic_id": comic, "current_page": 20, "total_pages": 20, "read_at": now.Add(-time.Second).UnixMilli()}}})
	if a.sync(); len(a.places) != 0 {
		t.Errorf("a batch brought it back: %v", a.places)
	}

	// Two days ahead, read an hour ago by that clock: what was read since counts.
	b.ahead = 48 * time.Hour
	if c := place(b, 11, time.Now().Add(-time.Hour)); c != 409 {
		t.Errorf("from before the mark: %d", c)
	}
	time.Sleep(2 * time.Millisecond)
	if c := place(b, 12, time.Now()); c != 200 {
		t.Errorf("%d", c)
	}
	time.Sleep(20 * time.Millisecond)
	if c := place(a, 13, time.Now()); c != 200 {
		t.Errorf("a page read later on a device with the right time: %d", c)
	}
	// An old one with that clock says no more than its time: it counts as now.
	old := newDevice(t, srv, "c", "")
	old.ahead = 48 * time.Hour
	place(old, 14, time.Now())
	time.Sleep(5 * time.Millisecond)
	if c := place(a, 15, time.Now()); c != 200 {
		t.Errorf("after an old one: %d", c)
	}
}

// Task 565.
func TestSessionSentTwiceCountsOnce(t *testing.T) {
	srv, _ := setupLibraryTest(t)
	d := newDevice(t, srv, "a", newApp)
	d.ahead = 48 * time.Hour
	start := time.Now().Add(-time.Hour)
	send := func(at time.Time) {
		d.ok("POST", "/reading/sessions", map[string]any{"comic_id": pathToID("X-Men/X-Men 001.cbz"), "series_id": "x-men",
			"started_at": at.Add(d.ahead).UTC().Format(time.RFC3339Nano), "pages_read": 8, "duration_s": 300})
	}
	send(start)
	time.Sleep(1100 * time.Millisecond)
	send(start)
	send(start.Add(-10 * time.Minute)) // another
	if _, n, _ := srv.Store.ListSessions(1, 10); n != 2 {
		t.Errorf("%d sessions, want 2", n)
	}
}

// Task 554: a renamed comic or series is told under its old id, and what a device
// sends under that still counts.
func TestDevicesFollowRenames(t *testing.T) {
	srv, dir := setupLibraryTest(t)
	was := pathToID("Batman (2016)/Batman 001.cbz")
	srv.Store.UpsertQueue(store.Queue{ID: "q", Name: "Next"}, []string{"batman-2016"})
	fresh, old := newDevice(t, srv, "new", newApp), newDevice(t, srv, "old", "")
	fresh.ok("POST", "/bookmarks", map[string]any{"items": []any{map[string]any{"comic_id": was, "page_num": 2}}})
	late := old.edit("q", add("x-men"))

	if c := fresh.ask("PUT", "/series/batman-2016/rename-folder", map[string]any{"name": "Batman by King"}); c.Code != 200 {
		t.Fatal(c.Code, c.Body)
	}
	now := pathToID("Batman by King/Batman 001.cbz")
	resp := fresh.sync()
	if resp.Moved == nil || resp.Moved.Comics[was] != now || resp.Moved.Series["batman-2016"] != "batman-by-king" {
		t.Fatalf("moved: %+v", resp.Moved)
	}
	if !slices.Equal(fresh.marks[now], []int{2}) {
		t.Errorf("bookmarks: %v", fresh.marks)
	}
	if r := fresh.sync(); r.Moved != nil && time.Since(time.UnixMilli(fresh.since)) > time.Second {
		t.Errorf("told again: %+v", r.Moved)
	}
	old.ok("PUT", "/reading/"+was, map[string]any{"current_page": 6, "total_pages": 20, "read_at": time.Now().UnixMilli()})
	if c := late(); c != 200 {
		t.Fatal(c)
	}
	old.sync()
	if old.places[now] != 6 || len(old.places) != 1 {
		t.Errorf("places: %v", old.places)
	}
	if got := old.queues["q"].SeriesIDs; !slices.Equal(got, []string{"batman-by-king", "x-men"}) {
		t.Errorf("queue: %v", got)
	}
	// Renamed on the disk too, and found by a scan.
	os.Rename(filepath.Join(dir, "X-Men", "X-Men 001.cbz"), filepath.Join(dir, "X-Men", "X-Men 1.cbz"))
	mustScan(t, srv, dir)
	if r := fresh.sync(); r.Moved == nil || r.Moved.Comics[pathToID("X-Men/X-Men 001.cbz")] != pathToID("X-Men/X-Men 1.cbz") {
		t.Errorf("a scan's rename: %+v", r.Moved)
	}
}

// Task 555.
func TestSyncSendsListsWhenTheyChange(t *testing.T) {
	srv, _ := setupLibraryTest(t)
	d := newDevice(t, srv, "a", newApp)
	if r := d.sync(); r.Lists != nil {
		t.Errorf("the same lists again: %+v", r.Lists)
	}
	d.ok("POST", "/collections", map[string]any{"name": "Best"})
	r := d.sync()
	if r.Lists == nil || len(r.Lists.Collections) != 1 {
		t.Fatalf("%+v", r.Lists)
	}
	d.ok("POST", fmt.Sprintf("/collections/%d/series", r.Lists.Collections[0].ID), map[string]any{"series_id": "x-men"})
	if r = d.sync(); r.Lists == nil || !slices.Equal(r.Lists.Collections[0].SeriesIDs, []string{"x-men"}) {
		t.Fatalf("%+v", r.Lists)
	}
	d.ok("POST", "/smart-filters", map[string]any{"name": "Not begun", "conditions": []any{map[string]any{"field": "status", "op": "eq", "value": "unread"}}})
	r = d.sync()
	if r.Lists == nil || len(r.Lists.SmartLists) == 0 {
		t.Fatalf("%+v", r.Lists)
	}
	for _, l := range r.Lists.SmartLists {
		var want []struct{ ID string }
		json.Unmarshal(d.ask("GET", fmt.Sprintf("/smart-filters/%d/series", l.ID), nil).Body.Bytes(), &want)
		var ids []string
		for _, s := range want {
			ids = append(ids, s.ID)
		}
		if !slices.Equal(l.SeriesIDs, ids) {
			t.Errorf("%s: %v, the page has %v", l.Name, l.SeriesIDs, ids)
		}
	}
	// Reading a series changes what is in a list, though the list is as it was.
	d.ok("PUT", "/reading/batch", map[string]any{"items": []any{map[string]any{"comic_id": pathToID("X-Men/X-Men 001.cbz"), "current_page": 9, "total_pages": 9}}})
	if r = d.sync(); r.Lists == nil {
		t.Error("not told that a smart list has other series")
	}
	if old := newDevice(t, srv, "b", "").sync(); old.Lists != nil || old.Moved != nil || old.Bookmarks != nil {
		t.Error("an old SpinRack got what it didn't ask for")
	}
}

// Task 567: a library put back from an older copy, and a device from after it.
func TestDevicesAndAnOlderCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lcs.db")
	open := func() *Server {
		st, err := store.NewStore(path)
		if err != nil {
			t.Fatal(err)
		}
		return &Server{ComicDirs: []string{t.TempDir()}, Store: st, AuthOff: true}
	}
	c1, c2 := pathToID("A/A 001.cbz"), pathToID("A/A 002.cbz")
	place := func(d *testDevice, id string, page int) {
		t.Helper()
		d.ok("PUT", "/reading/"+id, map[string]any{"current_page": page, "total_pages": 20, "read_at": time.Now().UnixMilli()})
	}
	srv := open()
	d, old := newDevice(t, srv, "new", newApp), newDevice(t, srv, "old", "")
	place(d, c1, 3)
	d.sync()
	old.sync()
	time.Sleep(10 * time.Millisecond)
	// As LCS makes its copies: the file alone can lack what is still in the -wal.
	older := filepath.Join(t.TempDir(), "older.db")
	if _, err := srv.Store.DB().Exec(`VACUUM INTO ?`, older); err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(older)
	if err != nil {
		t.Fatal(err)
	}
	srv.Store.Close()

	// An ordinary restart is nothing special.
	srv = open()
	d.srv, old.srv = srv, srv
	if d.sync(); d.since < 0 {
		t.Fatal("a restart looks like an older copy")
	}
	place(d, c1, 8)
	place(d, c2, 5)
	d.sync()
	old.sync()
	srv.Store.Close()

	time.Sleep(10 * time.Millisecond)
	for _, f := range []string{path + "-wal", path + "-shm"} {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, copied, fs.FileMode(0600)); err != nil {
		t.Fatal(err)
	}
	srv = open()
	defer srv.Store.Close()
	d.srv, old.srv = srv, srv
	if d.sync(); d.since != -1 {
		t.Fatal("not told that the library is an older one")
	}
	// It sends what it has and asks for everything.
	d.ok("PUT", "/reading/batch", map[string]any{"items": []any{
		map[string]any{"comic_id": c1, "current_page": 8, "total_pages": 20, "read_at": time.Now().UnixMilli()},
		map[string]any{"comic_id": c2, "current_page": 5, "total_pages": 20, "read_at": time.Now().UnixMilli()}}})
	d.since = 0
	d.sync()
	if want := map[string]int{c1: 8, c2: 5}; !reflect.DeepEqual(d.places, want) || d.since <= 0 {
		t.Errorf("after one refresh: %v", d.places)
	}
	if d.sync(); d.since < 0 {
		t.Error("told again")
	}
	old.sync()
	if old.since <= 0 || old.places[c1] != 8 || old.places[c2] != 5 {
		t.Errorf("the old one: %v", old.places)
	}
}

// Task 557.
func TestHealthChecksDontWaitForAStuckFolder(t *testing.T) {
	srv, _ := setupLibraryTest(t)
	stuck := make(chan struct{})
	var asked atomic.Int32
	was, wait := readFolder, healthWait
	readFolder = func(string) ([]os.DirEntry, error) { asked.Add(1); <-stuck; return nil, nil }
	healthWait = 20 * time.Millisecond
	defer func() { readFolder, healthWait = was, wait }()

	d := newDevice(t, srv, "a", "")
	for range 3 {
		start := time.Now()
		rec := d.ask("GET", "/healthz", nil)
		if rec.Code != 503 || !strings.Contains(rec.Body.String(), "server_id: ") || time.Since(start) > time.Second {
			t.Errorf("%d after %s: %s", rec.Code, time.Since(start), rec.Body)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("the stuck folder was asked %d times", n)
	}
	close(stuck)

	// What SpinRack asks twice a minute doesn't look at the comics at all.
	os.RemoveAll(srv.ComicDirs[0])
	rec := d.ask("GET", "/browse", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "X-Men") {
		t.Errorf("browse: %d %s", rec.Code, rec.Body)
	}
}

func BenchmarkSyncWithLists(b *testing.B) {
	st, err := store.NewStore(filepath.Join(b.TempDir(), "t.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	tx, _ := st.DB().Begin()
	must := func(_ sql.Result, err error) {
		if err != nil {
			b.Fatal(err)
		}
	}
	for i := range 2000 {
		must(tx.Exec(`INSERT INTO series (id, name, folder_path, issue_count, cover_path, writer, penciller) VALUES (?1, ?1, ?1, 20, '', '', '')`, fmt.Sprintf("s%d", i)))
		for j := range 20 {
			must(tx.Exec(`INSERT INTO issues (id, series_id, filename, position) VALUES (?, ?, ?, ?)`, fmt.Sprintf("c%d-%d", i, j), fmt.Sprintf("s%d", i), "x", j))
			must(tx.Exec(`INSERT INTO reading_progress (comic_id, current_page, total_pages) VALUES (?, 5, 5)`, fmt.Sprintf("c%d-%d", i, j*2)))
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	for range 5 {
		st.CreateSmartFilter("x", "", "", `[{"field":"status","op":"eq","value":"in_progress"}]`, "")
	}
	srv := &Server{Store: st, AuthOff: true}
	for _, with := range []string{"", newApp} {
		b.Run("with="+with, func(b *testing.B) {
			for b.Loop() {
				rec := httptest.NewRecorder()
				srv.HandleSync(rec, httptest.NewRequest("GET", fmt.Sprintf("/sync?since=%d&ids=digest&with=%s", time.Now().UnixMilli(), with), nil))
				if rec.Code != 200 || with != "" && !strings.Contains(rec.Body.String(), `"smart_lists"`) {
					b.Fatal(rec.Code, rec.Body)
				}
			}
		})
	}
}

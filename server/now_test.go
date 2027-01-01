package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

func nowServer(t *testing.T) *Server {
	t.Helper()
	srv, _ := seenServer(t)
	srv.ComicDirs = []string{"/comics", "/comics2"}
	for i, sr := range []store.Series{
		{ID: "saga", Name: "Saga", FolderPath: "/comics/Saga", CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		{ID: "old", Name: "Old", FolderPath: "/comics/Old", CreatedAt: time.Unix(0, 0)},
		{ID: "new", Name: "New", FolderPath: "/comics2/New", CreatedAt: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)},
	} {
		if err := srv.Store.UpsertSeries(sr); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := srv.Store.ReplaceIssues("saga", []store.Issue{
		{ID: "s12", SeriesID: "saga", Filename: "Saga 012.cbz", Number: "12"},
		{ID: "s13", SeriesID: "saga", Filename: "Saga Special.cbz"},
	}); err != nil {
		t.Fatal(err)
	}
	return srv
}

func putPage(t *testing.T, srv *Server, device, comic string, page, total int, at time.Time) {
	t.Helper()
	req := httptest.NewRequest("PUT", "/reading/"+comic, strings.NewReader(
		fmt.Sprintf(`{"current_page":%d,"total_pages":%d,"read_at":%d}`, page, total, at.UnixMilli())))
	req.SetBasicAuth("u", "pw")
	if device != "" {
		req.Header.Set("X-Device-ID", device)
		req.Header.Set("X-Device-Name", "iPad")
	}
	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func askNow(t *testing.T, srv *Server) NowResponse {
	t.Helper()
	rec := seenReq(srv, "/now", "pw", nil)
	var out NowResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return out
}

func readOn(out NowResponse, id string) *NowReading {
	for _, d := range out.Devices {
		if d.ID == id {
			return d.Read
		}
	}
	return nil
}

func TestNowSaysWhoReadsWhat(t *testing.T) {
	srv := nowServer(t)
	at := time.Now().Add(-time.Second) // a time ahead of ours counts as now, and two in the same millisecond clash
	putPage(t, srv, "ipad", "s12", 26, 52, at)
	if r := readOn(askNow(t, srv), "ipad"); r == nil || !r.Reading || r.Title != "Saga #12" || r.Page != 27 || r.Total != 52 || r.ComicID != "s12" {
		t.Fatalf("got %+v", r)
	}
	// Finished: no longer reading, still what it read last.
	putPage(t, srv, "ipad", "s12", 52, 52, at.Add(time.Millisecond))
	if r := readOn(askNow(t, srv), "ipad"); r == nil || r.Reading || r.Page != 52 {
		t.Fatalf("got %+v", r)
	}
	// Five minutes later it has cleared by itself.
	putPage(t, srv, "phone", "s13", 1, 9, at)
	out, err := srv.now(at.Add(readingFor + time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if r := readOn(*out, "phone"); r == nil || r.Reading || r.Title != "Saga Special" {
		t.Fatalf("got %+v", r)
	}
}

func TestNowIgnoresWhatIsNoReading(t *testing.T) {
	srv := nowServer(t)
	at := time.Now()
	putPage(t, srv, "ipad", "s12", 12, 12, at)             // marked as read in a list
	putPage(t, srv, "", "s13", 3, 9, at.Add(-2*time.Hour)) // says no device
	seenReq(srv, "/comics/s12/pages/3", "pw", map[string]string{"X-Device-ID": "ipad"})
	for _, d := range askNow(t, srv).Devices {
		if d.Read != nil {
			t.Fatalf("%s: %+v", d.ID, d.Read)
		}
	}
	// A page saved while offline doesn't replace a later one, nor count as now.
	putPage(t, srv, "ipad", "s12", 4, 12, at.Add(time.Second))
	putPage(t, srv, "ipad", "s13", 2, 9, at.Add(-time.Hour))
	if r := readOn(askNow(t, srv), "ipad"); r == nil || r.ComicID != "s12" {
		t.Fatalf("got %+v", r)
	}
	putPage(t, srv, "phone", "s13", 5, 9, at.Add(-30*time.Minute))
	if r := readOn(askNow(t, srv), "phone"); r == nil || r.Reading {
		t.Fatalf("got %+v", r)
	}
}

func TestNowFollowsARenamedComicAndDropsAGoneOne(t *testing.T) {
	srv := nowServer(t)
	at := time.Now()
	putPage(t, srv, "ipad", "s12", 4, 12, at)
	if err := srv.Store.MigrateComicIDFull("s12", "s12b", "Saga 12.cbz"); err != nil {
		t.Fatal(err)
	}
	if r := readOn(askNow(t, srv), "ipad"); r == nil || r.ComicID != "s12b" {
		t.Fatalf("got %+v", r)
	}
	if err := srv.Store.ReplaceIssues("saga", nil); err != nil {
		t.Fatal(err)
	}
	if r := readOn(askNow(t, srv), "ipad"); r != nil {
		t.Fatalf("got %+v", r)
	}
}

func TestNowCountsTheLibrary(t *testing.T) {
	srv := nowServer(t)
	out := askNow(t, srv)
	if out.Series != 3 || len(out.Folders) != 2 || out.Folders[0].Series != 2 || out.Folders[1].Series != 1 {
		t.Fatalf("got %+v", out)
	}
	if len(out.JustIn) != 2 || out.JustIn[0].ID != "new" || out.JustIn[1].ID != "saga" {
		t.Fatalf("just in: %+v", out.JustIn)
	}
}

func TestPagesByDayGoesByTheClockHere(t *testing.T) {
	srv := nowServer(t)
	la := time.FixedZone("PST", -8*3600)
	// 8 PM on the 30th here is already the 31st in UTC.
	for at, n := range map[time.Time]int{
		time.Date(2026, 12, 30, 20, 0, 0, 0, la): 10,
		time.Date(2026, 12, 31, 9, 0, 0, 0, la):  5,
		time.Date(2026, 12, 25, 0, 30, 0, 0, la): 2,
		time.Date(2026, 12, 24, 23, 0, 0, 0, la): 99, // eight days back
	} {
		if _, err := srv.Store.CreateSession(store.ReadingSession{ComicID: "s12", SeriesID: "saga", StartedAt: at, EndedAt: at, PagesRead: n, DurationS: 60}); err != nil {
			t.Fatal(err)
		}
	}
	days, err := srv.Store.PagesByDay(time.Date(2026, 12, 31, 12, 0, 0, 0, la), 7)
	if err != nil || len(days) != 7 {
		t.Fatal(days, err)
	}
	if days[0].Date != "2026-12-25" || days[0].Pages != 2 || days[5].Pages != 10 || days[6].Pages != 5 {
		t.Fatalf("got %+v", days)
	}
}

// Task 948: LCS holds an update back while this says why.
func TestNowSaysWhetherLCSIsBusy(t *testing.T) {
	srv, _ := setupLibraryTest(t)
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	if b := askNow(t, srv).Busy; b != "" {
		t.Fatalf("busy: %q", b)
	}
	page := func(from string) {
		r := httptest.NewRequest("GET", "/comics/"+pathToID("X-Men/X-Men 001.cbz")+"/pages/0", nil)
		r.RemoteAddr = from
		srv.NewRouter().ServeHTTP(httptest.NewRecorder(), r)
	}
	page("127.0.0.1:5000")
	if b := askNow(t, srv).Busy; b != "" {
		t.Errorf("read on this Mac: %q", b)
	}
	srv.Admin.ScanState.StartScan()
	if b := askNow(t, srv).Busy; b != "scanning" {
		t.Errorf("during a scan: %q", b)
	}
	srv.Admin.ScanState.FinishScan(admin.ScanResult{})
	page("192.168.1.9:5000")
	if b := askNow(t, srv).Busy; b != "reading" {
		t.Errorf("read on an iPad: %q", b)
	}
	if b := srv.busy(time.Now().Add(pagesFor + time.Second)); b != "" {
		t.Errorf("a while after the last page: %q", b)
	}
}

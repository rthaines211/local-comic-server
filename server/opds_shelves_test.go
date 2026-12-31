package server

import (
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/cache"
	"github.com/rthaines211/gutter-server/kosync"
	"github.com/rthaines211/gutter-server/store"
)

// newShelvesFixture has Batman (130 issues, and an annual), Saga (3) and Y (1),
// with a collection, a queue and two story arcs. It has no files: a catalog is
// made from what the scan found.
func newShelvesFixture(t *testing.T) *opdsFixture {
	t.Helper()
	dir := t.TempDir()
	st := newIntegrationTestStore(t)
	for _, c := range []struct {
		id, name, writer, publisher string
		year, issues                int
	}{
		{"batman", "Batman", "Tom King, Scott Snyder", "DC Comics", 2016, 130},
		{"saga", "Saga", "Brian K. Vaughan [1234]", "Image", 2012, 3},
		{"y", "Y: The Last Man & Co", "Brian K. Vaughan", "Vertigo", 2002, 1},
	} {
		if err := st.UpsertSeries(store.Series{ID: c.id, Name: c.name, FolderPath: filepath.Join(dir, c.id), IssueCount: c.issues,
			Writer: c.writer, Publisher: c.publisher, Year: c.year, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		var issues []store.Issue
		for i := range c.issues {
			file := fmt.Sprintf("%s (%d) %03d.cbz", c.id, c.year, i+1)
			issues = append(issues, store.Issue{ID: shelfComic(c.id, c.year, i+1), SeriesID: c.id, Filename: file, Number: fmt.Sprint(i + 1), Position: i})
		}
		if c.id == "batman" {
			issues = append(issues, store.Issue{ID: store.PathToID("batman/batman Annual 001.cbz"), SeriesID: "batman",
				Filename: "batman Annual 001.cbz", Number: "1", Format: "Annual", Position: 130})
		}
		if err := st.ReplaceIssues(c.id, issues); err != nil {
			t.Fatal(err)
		}
	}
	id, err := st.CreateCollection("Best & brightest", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, sr := range []string{"y", "saga"} {
		if err := st.AddSeriesToCollection(int(id), sr); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertQueue(store.Queue{ID: "a queue/1", Name: "Next month"}, []string{"saga", "batman"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertUserArc("user:1", "City of <Bane>", []string{shelfComic("batman", 2016, 2), shelfComic("saga", 2012, 1)}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertUserArc("user:2", "Nothing here", nil); err != nil {
		t.Fatal(err)
	}
	srv := &Server{ComicDirs: []string{dir}, Store: st, Cache: cache.NewLRU(100), Password: opdsTestPassword}
	return &opdsFixture{srv: srv, handler: srv.NewRouter(), dir: dir}
}

func shelfComic(series string, year, number int) string {
	return store.PathToID(fmt.Sprintf("%s/%s (%d) %03d.cbz", series, series, year, number))
}

func (f *opdsFixture) feed(t *testing.T, path string) atomFeed {
	t.Helper()
	rec := f.get(t, path)
	if rec.Code != 200 {
		t.Fatalf("%s: status %d: %s", path, rec.Code, rec.Body)
	}
	return parseFeed(t, rec.Body.String())
}

func (f atomFeed) titles() []string {
	var out []string
	for _, e := range f.Entries {
		out = append(out, e.Title)
	}
	return out
}

func (f atomFeed) href(rel string) string { return atomEntry{Links: f.Links}.href(rel) }

func (e atomEntry) href(rel string) string {
	if l := e.link(rel); l != nil {
		return l.Href
	}
	return ""
}

func TestOPDSShelves(t *testing.T) {
	fx := newShelvesFixture(t)
	want := func(path string, titles ...string) atomFeed {
		t.Helper()
		f := fx.feed(t, path)
		if got := f.titles(); !slices.Equal(got, titles) {
			t.Errorf("%s has %q, want %q", path, got, titles)
		}
		return f
	}
	root := want("/opds/", "Continue reading", "Next up", "Recently added", "All series", "Collections", "Queues", "Story arcs", "Publishers", "Writers", "Years")
	inside := map[string][]string{
		"Best & brightest": {"Y: The Last Man & Co", "Saga"},
		"Next month":       {"Saga", "Batman"},
		"City of <Bane>":   {"Batman #2", "Saga #1"},
		"DC Comics":        {"Batman"},
		"Image Comics":     {"Saga"},
		"Vertigo":          {"Y: The Last Man & Co"},
		"Scott Snyder":     {"Batman"},
		"2016":             {"Batman"},
		"2002":             {"Y: The Last Man & Co"},
		"Brian K. Vaughan": {"Saga", "Y: The Last Man & Co"},
		"Tom King":         {"Batman"},
		"2012":             {"Saga"},
	}
	for _, shelf := range root.Entries[4:] {
		f := fx.feed(t, shelf.href("subsection"))
		if f.Title != shelf.Title || f.ID != shelf.ID {
			t.Errorf("%s leads to %s (%s, %s)", shelf.Title, f.Title, shelf.ID, f.ID)
		}
		for _, e := range f.Entries {
			l := e.link("subsection")
			in := want(l.Href, inside[e.Title]...)
			delete(inside, e.Title)
			if up := in.href("up"); up != shelf.href("subsection") {
				t.Errorf("%s: up is %s", e.Title, up)
			}
			if comics := strings.Contains(l.Type, "kind=acquisition"); comics != (in.Entries[0].href("http://opds-spec.org/acquisition") != "") {
				t.Errorf("%s: link type %s", e.Title, l.Type)
			}
		}
	}
	if len(inside) > 0 {
		t.Errorf("not found: %v", inside)
	}
	want("/opds/years", "2016", "2012", "2002")
	for _, path := range []string{"/opds/collections/99", "/opds/collections/x", "/opds/queues/x", "/opds/arcs/x"} {
		if rec := fx.get(t, path); rec.Code != 404 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

// SpinRack reads a catalog too, and takes what isn't one of these for a series:
// lib/services/opds_client.dart, _views, as it was in 1.0.3. A shelf it goes
// into takes the comics from their series.
func TestOldSpinRackPassesNewShelvesOver(t *testing.T) {
	views := regexp.MustCompile(`(?i)deck|keep|latest|recent|want|reading-?list|readlist|collection|publisher|search|favou?rite|history`)
	var into []string
	for _, e := range newShelvesFixture(t).feed(t, "/opds/").Entries {
		if !views.MatchString(e.Title + " " + e.ID + " " + strings.Split(e.href("subsection"), "?")[0]) {
			into = append(into, e.Title)
		}
	}
	if !slices.Equal(into, []string{"Continue reading", "All series"}) {
		t.Errorf("it goes into %q", into)
	}
}

func TestOPDSLongSeriesComesInPages(t *testing.T) {
	fx := newShelvesFixture(t)
	first := fx.feed(t, "/opds/series/batman")
	if len(first.Entries) != 100 || first.href("next") != "/opds/series/batman?page=2" || first.href("previous") != "" {
		t.Fatalf("%d issues, next %q", len(first.Entries), first.href("next"))
	}
	second := fx.feed(t, first.href("next"))
	if len(second.Entries) != 31 || second.href("next") != "" || second.href("previous") != "/opds/series/batman" || second.ID != first.ID {
		t.Fatalf("%d issues, next %q, previous %q", len(second.Entries), second.href("next"), second.href("previous"))
	}
	if a, b, c := first.Entries[99].Title, second.Entries[0].Title, second.Entries[30].Title; a != "Batman #100" || b != "Batman #101" || c != "Batman Annual #1" {
		t.Errorf("%s, %s ... %s", a, b, c)
	}
	if f := fx.feed(t, "/opds/series/batman?page=99999999999999"); len(f.Entries) != 0 {
		t.Errorf("%d issues past the end", len(f.Entries))
	}
}

func TestOPDSFindsIssues(t *testing.T) {
	fx := newShelvesFixture(t)
	if err := fx.srv.Store.UpsertProgress(store.Progress{ComicID: shelfComic("batman", 2016, 12), CurrentPage: 4, TotalPages: 20}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"batman+12", "batman+%2312", "BATMAN+012"} {
		f := fx.feed(t, "/opds/search?q="+q)
		if len(f.Entries) == 0 || f.Entries[0].Title != "Batman #12" {
			t.Fatalf("%s: %q", q, f.titles())
		}
		if l := f.Entries[0].link("http://vaemendis.net/opds-pse/stream"); l == nil || l.LastRead != "4" || l.Count != "20" {
			t.Errorf("%s: stream link %+v", q, l)
		}
	}
	// A series and its issues are never in one list.
	f := fx.feed(t, "/opds/search?q=batman")
	if !slices.Equal(f.titles(), []string{"Batman", "Issues: batman"}) {
		t.Fatalf("%q", f.titles())
	}
	issues := fx.feed(t, f.Entries[1].href("subsection"))
	if len(issues.Entries) != 100 || issues.href("next") != "/opds/search/issues?q=batman&page=2" {
		t.Errorf("%d issues, next %q", len(issues.Entries), issues.href("next"))
	}
	if f := fx.feed(t, "/opds/search?q="+strings.Repeat("%25", 3)); len(f.Entries) != 0 {
		t.Errorf("%q", f.titles())
	}
}

func TestOPDSNextUp(t *testing.T) {
	fx := newShelvesFixture(t)
	at := time.Now().Add(-time.Hour).UnixMilli()
	read := func(id string, page, total int) {
		t.Helper()
		at += 1000
		readAt := at
		if err := fx.srv.Store.UpsertProgress(store.Progress{ComicID: id, CurrentPage: page, TotalPages: total, ReadAt: &readAt}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(titles ...string) {
		t.Helper()
		if got := fx.feed(t, "/opds/next-up").titles(); !slices.Equal(got, titles) {
			t.Errorf("next up: %q, want %q", got, titles)
		}
	}
	want()
	read(shelfComic("saga", 2012, 1), 20, 20)
	want("Saga #2")
	read(shelfComic("batman", 2016, 3), 20, 20)
	want("Batman #4", "Saga #2")
	read(shelfComic("batman", 2016, 4), 0, 20) // only looked at
	want("Batman #4", "Saga #2")
	read(shelfComic("saga", 2012, 2), 5, 20) // Continue reading has it
	want("Batman #4")
	read(shelfComic("saga", 2012, 2), 20, 20)
	want("Saga #3", "Batman #4")
	read(shelfComic("saga", 2012, 3), 20, 20) // the last one
	want("Batman #4")
	// Marked as read all at once.
	var marks []store.Progress
	for i := range 10 {
		marks = append(marks, store.Progress{ComicID: shelfComic("batman", 2016, i+1), CurrentPage: 20, TotalPages: 20})
	}
	if err := fx.srv.Store.BatchUpsertProgress(marks); err != nil {
		t.Fatal(err)
	}
	want("Batman #11")
}

// Only an e-reader gets the width in its page links: see fromKOReader.
func TestOPDSWidthForEReaders(t *testing.T) {
	fx := newOPDSFixture(t)
	link := func(agent string) string {
		req := httptest.NewRequest("GET", "/opds/series/saga", nil)
		req.SetBasicAuth("x", opdsTestPassword)
		req.Header.Set("User-Agent", agent)
		rec := httptest.NewRecorder()
		fx.handler.ServeHTTP(rec, req)
		return parseFeed(t, rec.Body.String()).Entries[0].href("http://vaemendis.net/opds-pse/stream")
	}
	pages := "/comics/" + fx.cbzID + "/pages/{pageNumber}"
	for agent, want := range map[string]string{
		"KOReader/2026.03 (Linux; armv7l; Kobo; https://github.com/koreader/koreader) LuaSocket/3.0": pages + "?width={maxWidth}",
		"Dart/3.11 (dart:io)": pages,
		"Panels/5.0":          pages,
		"":                    pages,
	} {
		if got := link(agent); got != want {
			t.Errorf("%s: %s", agent, got)
		}
	}
}

func (f *opdsFixture) push(t *testing.T, doc, device string, page, total int) {
	t.Helper()
	time.Sleep(2 * time.Millisecond) // a place is newer by the millisecond
	body := fmt.Sprintf(`{"document":%q,"progress":"%d","percentage":%.4f,"device":%q,"device_id":%q}`, doc, page, float64(page)/float64(total), device, device)
	if rec := f.kosyncReq(t, "PUT", "/kosync/syncs/progress", body, kosync.KeyFor(opdsTestPassword)); rec.Code != 200 {
		t.Fatalf("push: %d %s", rec.Code, rec.Body)
	}
}

func (f *opdsFixture) pull(t *testing.T, doc string) string {
	t.Helper()
	return decodeProgress(t, f.kosyncReq(t, "GET", "/kosync/syncs/progress/"+doc, "", kosync.KeyFor(opdsTestPassword))).Progress
}

// An e-reader that was away sends old pages, one for each day it was offline.
func TestLateKOReaderPushKeepsNewerPlace(t *testing.T) {
	fx := newOPDSFixture(t)
	addPages(t, fx.cbzPath, 40, "")
	doc := fx.cbzDigest(t)
	place := func(want int) {
		t.Helper()
		if p, err := fx.srv.Store.GetProgress(fx.cbzID); err != nil || p.CurrentPage != want {
			t.Errorf("place %+v (%v), want page %d", p, err, want)
		}
	}
	fx.push(t, doc, "kobo", 5, 40)
	place(4)
	fx.push(t, doc, "kobo", 3, 40) // its own place: paging back is fine
	place(2)
	backdatePush(t, fx.srv.Store, doc)
	if err := fx.srv.Store.UpsertProgress(store.Progress{ComicID: fx.cbzID, CurrentPage: 30, TotalPages: 40}); err != nil {
		t.Fatal(err)
	}
	later := func(d time.Duration) { // time goes by for what is held
		if h, err := fx.srv.Store.GetKosyncHeld(fx.cbzID, "kobo", "kobo"); err == nil {
			h.At = h.At.Add(-d)
			fx.srv.Store.HoldKosync(*h)
		}
	}
	for _, page := range []int{6, 9, 12, 12} {
		fx.push(t, doc, "kobo", page, 40)
		place(30)
		if got := fx.pull(t, doc); got != "31" {
			t.Errorf("after page %d the e-reader is told %s", page, got)
		}
	}
	// Somebody reads on from there, so that is the place now. The app's place is
	// made older than what is held, as it would be.
	backdatePlace(t, fx.srv.Store, fx.cbzID, time.Hour)
	later(time.Minute)
	fx.push(t, doc, "kobo", 12, 40) // the same page: only opened and closed
	place(30)
	later(time.Minute)
	fx.push(t, doc, "kobo", 13, 40)
	place(12)
	fx.push(t, doc, "kobo", 11, 40)
	place(10)
	// Further on always counts, from any device.
	fx.push(t, doc, "boox", 20, 40)
	place(19)
	fx.push(t, doc, "kobo", 14, 40)
	place(19)
}

// Marked unread in SpinRack: an old page doesn't bring the comic back.
func TestLateKOReaderPushKeepsUnread(t *testing.T) {
	fx := newOPDSFixture(t)
	addPages(t, fx.cbzPath, 40, "")
	doc := fx.cbzDigest(t)
	fx.push(t, doc, "kobo", 5, 40)
	if err := fx.srv.Store.BatchDeleteProgress([]string{fx.cbzID}, nil); err != nil {
		t.Fatal(err)
	}
	fx.push(t, doc, "kobo", 5, 40)
	if p, err := fx.srv.Store.GetProgress(fx.cbzID); err == nil {
		t.Errorf("it is at page %d again", p.CurrentPage)
	}
}

func TestKOReaderFindsARenamedComic(t *testing.T) {
	for _, method := range []string{"binary", "filename"} {
		for _, pushed := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, pushed %v", method, pushed), func(t *testing.T) {
				fx := newOPDSFixture(t)
				addPages(t, fx.cbzPath, 40, "")
				doc := fx.cbzDigest(t)
				if method == "filename" {
					doc = kosync.FilenameDigest(fx.cbzPath)
				}
				fx.srv.kosyncIndexer().reindex(fx.srv, true)
				if pushed {
					fx.push(t, doc, "kobo", 5, 40)
				}
				to := store.PathToID("Saga/Saga #001 - Chapter One.cbz")
				req := httptest.NewRequest("PUT", "/comics/"+fx.cbzID+"/rename", strings.NewReader(`{"name":"Saga #001 - Chapter One"}`))
				req.SetBasicAuth("x", opdsTestPassword)
				rec := httptest.NewRecorder()
				fx.handler.ServeHTTP(rec, req)
				if rec.Code != 200 {
					t.Fatalf("rename: %d %s", rec.Code, rec.Body)
				}
				if err := fx.srv.Store.UpsertProgress(store.Progress{ComicID: to, CurrentPage: 20, TotalPages: 40}); err != nil {
					t.Fatal(err)
				}
				backdatePush(t, fx.srv.Store, doc)
				check := func(when string) {
					t.Helper()
					if got := fx.pull(t, doc); got != "21" {
						t.Errorf("%s the e-reader is told page %q, want 21", when, got)
					}
				}
				check("after the rename")
				// Details written into the file change its contents, not its pages.
				addPages(t, filepath.Join(fx.dir, "Saga", "Saga #001 - Chapter One.cbz"), 40, "<ComicInfo><Title>Chapter One</Title></ComicInfo>")
				fx.srv.kosyncIndexer().reindex(fx.srv, true)
				check("after a new scan")
				fx.push(t, doc, "kobo", 25, 40)
				if p, err := fx.srv.Store.GetProgress(to); err != nil || p.CurrentPage != 24 {
					t.Errorf("place %+v (%v), want page 24", p, err)
				}
				// Another edition in its place: page 40 of 40 isn't the end of it.
				addPages(t, filepath.Join(fx.dir, "Saga", "Saga #001 - Chapter One.cbz"), 60, "")
				fx.srv.Cache = cache.NewLRU(100) // a scan notices the new file
				fx.srv.kosyncIndexer().reindex(fx.srv, true)
				fx.push(t, doc, "kobo", 40, 40)
				if p, _ := fx.srv.Store.GetProgress(to); p == nil || p.CurrentPage != 24 {
					t.Errorf("place %+v, want page 24", p)
				}
			})
		}
	}
}

func backdatePush(t *testing.T, st *store.Store, doc string) {
	t.Helper()
	if raw, err := st.GetKosyncProgress(doc); err == nil {
		raw.Timestamp = raw.Timestamp.Add(-2 * time.Hour)
		if err := st.UpsertKosyncProgress(*raw); err != nil {
			t.Fatal(err)
		}
	}
}

func backdatePlace(t *testing.T, st *store.Store, comicID string, by time.Duration) {
	t.Helper()
	at := time.Now().Add(-by)
	if _, err := st.DB().Exec(`UPDATE reading_progress SET updated_at = ?, read_at = NULL WHERE comic_id = ?`,
		at.UTC().Format("2006-01-02 15:04:05"), comicID); err != nil {
		t.Fatal(err)
	}
}

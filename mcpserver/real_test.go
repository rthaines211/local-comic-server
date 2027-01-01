package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rthaines211/gutter-server/cache"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// realServer is LCS itself, its routes and its library, with a ComicVine key and a
// stand-in for ComicVine. folders says how many comics each folder has.
func realServer(t *testing.T, site *testvine.Site, folders map[string]int, own ...[]byte) (*server.Server, *httptest.Server) {
	t.Helper()
	comic, err := os.ReadFile("../server/testdata/test.cbz")
	if err != nil {
		t.Fatal(err)
	}
	if len(own) > 0 {
		comic = own[0]
	}
	root := t.TempDir()
	for name, n := range folders {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= n; i++ {
			if err := os.WriteFile(filepath.Join(root, name, fmt.Sprintf("%s %03d.cbz", name, i)), comic, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	st, err := store.NewStore(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv := server.NewServer([]string{root}, st, cache.NewLRU(100))
	srv.CoverDir, srv.Password = t.TempDir(), pw
	w := enrichment.NewWorker(st, site.Client(t))
	srv.Enrichment, srv.Admin = w, &admin.Admin{Store: st, Vine: w, CoverDir: srv.CoverDir, ScanState: admin.NewScanState()}
	if err := server.ScanLibrary(srv.ComicDirs, st, srv.CoverDir, admin.NewScanState()); err != nil {
		t.Fatal(err)
	}
	w.Start()
	t.Cleanup(w.Stop)
	w.Kick()
	web := httptest.NewServer(srv.NewRouter())
	t.Cleanup(web.Close)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if n, err := st.CountSeriesNotLookedUp(); err != nil {
			t.Fatal(err)
		} else if n == 0 {
			return srv, web
		}
		if time.Now().After(end) {
			t.Fatal("not all looked up")
		}
	}
}

func askReal(t *testing.T, web *httptest.Server, path string, to any) {
	t.Helper()
	r, _ := http.NewRequest("GET", web.URL+path, nil)
	r.SetBasicAuth("lcs", pw)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(to); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%s: %d %v", path, resp.StatusCode, err)
	}
}

func realClaude(t *testing.T, web *httptest.Server) *mcp.ClientSession {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "allow-matches"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return connect(t, NewServer(Config{URL: web.URL, Password: pw, Dir: dir}, NewLibrary(NewClient(web.URL, pw))))
}

// Claude is shown what LCS's own picker shows, in its order.
func TestSearchIsThePickers(t *testing.T) {
	site := &testvine.Site{}
	dc2016, _ := site.AddBatmen()
	site.AddIssues(dc2016, 163)
	_, web := realServer(t, site, map[string]int{"Batman (2016)": 3})
	cs := realClaude(t, web)
	all := call[findOut](t, cs, "find_series", nil)
	id := all.Series[0].ID
	for _, words := range []string{"Batman", "batman 2016", "Batman Tale 7"} {
		var picker []admin.VolumeHit
		askReal(t, web, "/review/search?series="+url.QueryEscape(id)+"&q="+url.QueryEscape(words), &picker)
		got := call[searchOut](t, cs, "search_matches", map[string]any{"series_id": id, "words": words})
		if len(got.Matches) != min(len(picker), maxHits) {
			t.Fatalf("%s: %d of %d", words, len(got.Matches), len(picker))
		}
		for i, m := range got.Matches {
			if m.ID != "comicvine:"+picker[i].VolumeID {
				t.Errorf("%s, %d: %s, the picker has %s", words, i, m.ID, picker[i].VolumeID)
			}
		}
	}
	if got := call[searchOut](t, cs, "search_matches", map[string]any{"series_id": id, "words": "Batman"}); got.Matches[0].ID != fmt.Sprint("comicvine:", dc2016) {
		t.Errorf("first is %+v", got.Matches[0])
	}
}

// From a choice that isn't the guess to another match in its place, with a server
// that really ties the comics to issues.
func TestChooseAndReplaceForReal(t *testing.T) {
	site := &testvine.Site{}
	old := site.Add("Paper Moons", 1988, 6, "Old Press")
	twin := site.Add("Paper Moons", 1988, 6, "Old Press") // the same name, year, publisher and count
	other := site.Add("Paper Moons", 1993, 12, "New Press")
	for _, v := range []int{old, twin, other} {
		site.AddIssues(v, 6)
	}
	srv, web := realServer(t, site, map[string]int{"Paper Moons": 2})
	cs := realClaude(t, web)
	waits := call[waitingOut](t, cs, "series_to_match", nil)
	if len(waits.Series) != 1 || waits.Series[0].Guess == nil || len(waits.Series[0].Choices) != 2 {
		t.Fatalf("waiting %+v", waits)
	}
	w := waits.Series[0]
	save := func(name string, m matchInfo, found, replaces string) {
		t.Helper()
		args := map[string]any{"series_id": w.ID, "series_name": name, "match_id": m.ID, "match": m.Match, "found_with": found, "file_warning": w.FileWarning}
		if replaces != "" {
			args["replaces"] = replaces
		}
		call[saveOut](t, cs, "save_match", args)
		now := call[matchOut](t, cs, "series_match", map[string]any{"id": w.ID})
		if now.State != "matched" || now.Match == nil || now.Match.ID != m.ID || now.ByItself {
			t.Errorf("after %s it is %+v", m.ID, now)
		}
		if e, err := srv.Store.GetSeriesEnrichment(w.ID); err != nil || fmt.Sprint("comicvine:", e.VolumeID) != m.ID || fmt.Sprint(e.StartYear) != m.Year {
			t.Errorf("details %+v %v", e, err)
		}
	}
	second := w.Choices[0]
	save(w.Name, second, serversChoices, "")
	if n := call[waitingOut](t, cs, "series_to_match", nil).Count; n != 0 {
		t.Errorf("%d still wait", n)
	}

	found := call[searchOut](t, cs, "search_matches", map[string]any{"series_id": w.ID, "words": "Paper Moons"})
	for _, m := range found.Matches {
		if m.ID == second.ID {
			continue
		}
		now := call[matchOut](t, cs, "series_match", map[string]any{"id": w.ID})
		args := map[string]any{"series_id": w.ID, "series_name": now.Name, "match_id": m.ID, "match": m.Match, "found_with": "Paper Moons", "file_warning": w.FileWarning}
		wantNotSaved(t, cs, args, msgNotWaiting)
		wantNotSaved(t, cs, with(args, "replaces", "Something Else (2001)"), "It is matched to "+now.Match.Match+", so replaces should be that. Nothing was saved.")
		save(now.Name, m, "Paper Moons", now.Match.Match)
	}
	if len(found.Matches) != 3 {
		t.Errorf("found %+v", found)
	}
}

// What Claude tells of a year is what LCS counted, past the newest 200 sessions.
func TestYearForReal(t *testing.T) {
	site := &testvine.Site{}
	srv, web := realServer(t, site, map[string]int{"Paper Moons": 2})
	all, err := srv.Store.ListSeries()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 450 {
		at := time.Date(2025, 2, 1+i/2, 12+i%2, 0, 0, 0, time.Local)
		if _, err := srv.Store.CreateSession(store.ReadingSession{ComicID: fmt.Sprint("c", i), SeriesID: all[0].ID, StartedAt: at, EndedAt: at.Add(time.Minute), PagesRead: 10, DurationS: 60}); err != nil {
			t.Fatal(err)
		}
	}
	cs := realClaude(t, web)
	got := call[yearOut](t, cs, "reading_year", map[string]any{"year": 2025})
	var stats server.StatsSummaryResponse
	askReal(t, web, "/stats/summary", &stats)
	if got.Sessions != 450 || got.Pages != 4500 || got.Pages != stats.AllTime.PagesRead || got.Minutes*60 != stats.AllTime.TimeReadS ||
		got.DaysRead != 225 || got.LongestStreak != 225 || got.BusiestDay != "2025-02-01" || got.TopSeries[0] != (yearName{"Paper Moons", 4500}) {
		t.Errorf("year %+v\nstats %+v", got, stats.AllTime)
	}
}

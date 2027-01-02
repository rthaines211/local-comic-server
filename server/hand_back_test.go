package server

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

type detailsAnswer struct {
	Source  string
	URL     string
	Missing []int
	Typed   []string
	Issues  map[string][]string
}

func detailsOf(t *testing.T, srv *Server, id string) (d detailsAnswer) {
	t.Helper()
	if code := call(t, srv, "GET", "/series/"+id+"/details", "", &d); code != http.StatusOK {
		t.Fatalf("details = %d", code)
	}
	return d
}

// withVine is a library that a stand-in ComicVine is asked about.
func withVine(t *testing.T, site *testvine.Site) *Server {
	t.Helper()
	srv := newTestServer(t)
	w := enrichment.NewWorker(srv.Store, site.Client(t))
	w.Reading = func() bool { return true } // as in main.go: nothing is asked before its comics are read
	srv.Enrichment = w
	srv.Admin = &admin.Admin{Store: srv.Store, Vine: w}
	w.Start()
	t.Cleanup(w.Stop)
	return srv
}

func onlySeries(t *testing.T, srv *Server) string {
	t.Helper()
	all, err := srv.Store.ListSeries()
	if err != nil || len(all) != 1 {
		t.Fatalf("%d series, %v", len(all), err)
	}
	return all[0].ID
}

func matchedTo(t *testing.T, srv *Server) (id string, volume int) {
	t.Helper()
	id = onlySeries(t, srv)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if e, err := srv.Store.GetSeriesEnrichment(id); err == nil && e.VolumeID > 0 {
			if st, err := srv.Store.GetEnrichmentState(id); err == nil && st.Status == "enriched" {
				return id, e.VolumeID
			}
		}
		if st, err := srv.Store.GetEnrichmentState(id); err == nil && (st.Status == "unmatched" || st.Status == "pending_review") {
			return id, 0
		}
	}
	t.Fatal("never looked up")
	return
}

// Task 350.
func TestAFolderCalledNewIsWhatItsComicsSay(t *testing.T) {
	for _, c := range []struct {
		folder string
		series []string
		found  bool
	}{
		{"New", []string{"Saga", "Saga", ""}, true},
		{"Downloads", []string{"Saga", "Saga", "Saga"}, true},
		{"New", []string{"Saga", "", ""}, false},
		{"New", []string{"Saga", "Saga", "Batman"}, false},
		{"Newest Hour", []string{"Saga", "Saga", "Saga"}, false}, // a name of its own
	} {
		site := &testvine.Site{}
		saga := site.Add("Saga", 2012, 66, "Image")
		site.AddIssues(saga, 66)
		root := t.TempDir()
		for i, series := range c.series {
			tagged(t, root, fmt.Sprintf("%s/%s %03d.cbz", c.folder, c.folder, i+1), "<Series>"+series+"</Series>")
		}
		srv := withVine(t, site)
		mustScan(t, srv, root)
		srv.Enrichment.Kick()
		id, volume := matchedTo(t, srv)
		if (volume == saga) != c.found {
			t.Errorf("%s %q: volume %d; asked %q", c.folder, c.series, volume, site.Asked)
		}
		if s, _ := srv.Store.GetSeries(id); s.Name != c.folder {
			t.Errorf("%s is called %q now", c.folder, s.Name)
		}
	}
}

// Tasks 346 and 353.
func TestTypedDetailsGoBackToTheMatch(t *testing.T) {
	site := &testvine.Site{}
	saga := site.Add("Saga", 2012, 66, "Image")
	site.AddIssues(saga, 66)
	site.Vols[0].Description = "A family in space."
	root := t.TempDir()
	for _, n := range []int{1, 2, 4, 7} {
		tagged(t, root, fmt.Sprintf("Saga (2012)/Saga %03d.cbz", n), "")
	}
	srv := withVine(t, site)
	mustScan(t, srv, root)
	srv.Enrichment.Kick()
	id, _ := matchedTo(t, srv)
	d := detailsOf(t, srv, id)
	if !reflect.DeepEqual(d.Missing, []int{3, 5, 6}) || d.URL != fmt.Sprintf("https://comicvine.gamespot.com/volume/4050-%d/", saga) || len(d.Typed) != 0 {
		t.Errorf("before: %+v", d)
	}
	before := detail(t, srv, id)
	comic := before.Issues[2]

	patch := func(path, body string, want int) {
		t.Helper()
		method := "PATCH"
		if path[len(path)-5:] == "reset" {
			method = "POST"
		}
		if code := call(t, srv, method, path, body, nil); code != want {
			t.Fatalf("%s %s = %d, want %d", path, body, code, want)
		}
	}
	patch("/series/"+id+"/metadata", `{"description":"mine","publisher":"Me","year":1999,"writer":"Ann","penciller":"Bob","genres":["Odd"]}`, 204)
	patch("/comics/"+comic.ID+"/metadata", `{"title":"mine","summary":"mine","number":"5","format":"one-shot"}`, 204)
	d = detailsOf(t, srv, id)
	if !reflect.DeepEqual(d.Typed, store.SeriesFields) || !reflect.DeepEqual(d.Issues[comic.ID], []string{"title", "summary", "number", "format"}) {
		t.Errorf("typed: %+v", d)
	}

	reset := "/series/" + id + "/metadata/reset"
	patch(reset, `{"fields":["publisher"]}`, 204)
	now := detail(t, srv, id)
	if now.Publisher != before.Publisher || now.Description != "mine" || now.Year != 1999 {
		t.Errorf("only the publisher goes back: %+v", now)
	}
	patch(reset, `{"fields":["writer"]}`, 204)
	if typed := detailsOf(t, srv, id).Typed; !reflect.DeepEqual(typed, []string{"description", "year", "penciller", "genres"}) {
		t.Errorf("left: %q", typed)
	}
	patch(reset, `{"fields":["name"]}`, 400)
	patch(reset, `{"fields":["description","year","penciller","genres"]}`, 204)
	patch("/comics/"+comic.ID+"/metadata/reset", `{"fields":["title","summary","number","format"]}`, 204)
	d = detailsOf(t, srv, id)
	if len(d.Typed) != 0 || len(d.Issues) != 0 || !reflect.DeepEqual(d.Missing, []int{3, 5, 6}) {
		t.Errorf("after: %+v", d)
	}
	now = detail(t, srv, id)
	if !reflect.DeepEqual(now, before) {
		t.Errorf("not as it was:\n%+v\n%+v", now, before)
	}
}

func TestTypedDetailsStayWhenTheMatchCantBeHad(t *testing.T) {
	site := &testvine.Site{}
	site.AddIssues(site.Add("Saga", 2012, 66, "Image"), 66)
	root := t.TempDir()
	for n := 1; n < 4; n++ {
		tagged(t, root, fmt.Sprintf("Saga (2012)/Saga %03d.cbz", n), "")
	}
	srv := withVine(t, site)
	mustScan(t, srv, root)
	srv.Enrichment.Kick()
	id, _ := matchedTo(t, srv)
	call(t, srv, "PATCH", "/series/"+id+"/metadata", `{"description":"mine"}`, nil)
	srv.Admin.Vine = nil // the key was taken out
	if code := call(t, srv, "POST", "/series/"+id+"/metadata/reset", `{"fields":["description"]}`, nil); code != http.StatusConflict {
		t.Errorf("reset = %d", code)
	}
	if d := detail(t, srv, id); d.Description != "mine" {
		t.Errorf("description %q", d.Description)
	}
}

func TestTypedDetailsGoBackToTheFile(t *testing.T) {
	root := t.TempDir()
	for i := 1; i < 3; i++ {
		tagged(t, root, fmt.Sprintf("Odd/Odd %03d.cbz", i), fmt.Sprintf("<Title>T%d</Title><Publisher>Image</Publisher><Year>2001</Year><Genre>Noir</Genre>", i))
	}
	srv := newTestServer(t)
	mustScan(t, srv, root)
	id := onlySeries(t, srv)
	before := detail(t, srv, id)
	call(t, srv, "PATCH", "/series/"+id+"/metadata", `{"writer":"","publisher":"Me","year":1999,"genres":["Odd"]}`, nil)
	call(t, srv, "PATCH", "/comics/"+before.Issues[0].ID+"/metadata", `{"title":"mine","number":"9"}`, nil)
	if d := detailsOf(t, srv, id); len(d.Typed) != 4 || d.URL != "" {
		t.Errorf("typed: %+v", d)
	}
	call(t, srv, "POST", "/series/"+id+"/metadata/reset", `{"fields":["writer","publisher","year","genres"]}`, nil)
	call(t, srv, "POST", "/comics/"+before.Issues[0].ID+"/metadata/reset", `{"fields":["title","number"]}`, nil)
	now := detail(t, srv, id)
	if !reflect.DeepEqual(now, before) {
		t.Errorf("not as it was:\n%+v\n%+v", now, before)
	}
}

// Task 693: the Mac's file list shows how big each comic is.
func TestDetailsSayHowBigTheFilesAre(t *testing.T) {
	srv, root := annualLibrary(t)
	mustScan(t, srv, root)
	var d struct{ Sizes map[string]int64 }
	call(t, srv, "GET", "/series/batman-2016/details", "", &d)
	shown := detail(t, srv, "batman-2016")
	annuals := 0
	for _, i := range shown.Issues {
		if d.Sizes[i.ID] <= 0 {
			t.Errorf("%s has no size", i.Name)
		}
		if i.AnnualSeriesID != "" {
			annuals++
		}
	}
	if annuals == 0 || len(d.Sizes) != len(shown.Issues) {
		t.Errorf("%d sizes for %d comics, %d of them annuals", len(d.Sizes), len(shown.Issues), annuals)
	}
}

package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

type pickFixture struct {
	srv   *Server
	site  *testvine.Site
	root  string
	saga  string // the series
	vol   int
	extra int // a volume of one issue
}

func newPickFixture(t *testing.T) *pickFixture {
	t.Helper()
	f := &pickFixture{site: &testvine.Site{}, root: t.TempDir()}
	f.vol = f.site.Add("Saga", 2012, 5, "Image")
	f.site.AddIssues(f.vol, 5)
	f.extra = f.site.Add("Saga: The Extra", 2013, 1, "Image")
	f.site.AddIssues(f.extra, 1)
	for _, n := range []string{"001", "002", "003 variant scan"} {
		tagged(t, f.root, "saga 2012 digital/Saga "+n+".cbz", "")
	}
	tagged(t, f.root, "saga 2012 digital/Saga extra pages.cbz", "")
	f.srv = newTestServer(t)
	f.scan(t)
	f.srv.Enrichment = enrichment.NewWorker(f.srv.Store, f.site.Client(t))
	f.srv.Admin = &admin.Admin{Store: f.srv.Store, Vine: f.srv.Enrichment}
	f.saga = onlySeries(t, f.srv)
	if err := f.srv.Enrichment.Pick(f.saga, f.vol); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *pickFixture) scan(t *testing.T) {
	t.Helper()
	if err := ScanLibrary([]string{f.root}, f.srv.Store, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
}

func (f *pickFixture) details(t *testing.T, file string) store.IssueEnrichment {
	t.Helper()
	e, err := f.srv.Store.GetIssueEnrichment(pathToID("saga 2012 digital/" + file))
	if err != nil {
		return store.IssueEnrichment{}
	}
	return *e
}

// Task 378.
func TestPickTheIssueOfAComic(t *testing.T) {
	f := newPickFixture(t)
	const file = "Saga extra pages.cbz"
	at := "/comics/" + pathToID("saga 2012 digital/"+file) + "/match"

	var c admin.IssueChoices
	if code := call(t, f.srv, "GET", at, "", &c); code != 200 || c.IssueID != 0 || c.ByHand || c.Volume == nil || c.Volume.Name != "Saga" || len(c.Issues) != 5 || c.Issues[4].Number != "5" {
		t.Fatalf("%d %+v", code, c)
	}
	var did struct{ Before *store.IssuePick }
	if code := call(t, f.srv, "PUT", at, fmt.Sprintf(`{"volume_id":%d,"issue_id":%d}`, f.vol, f.vol*1000+4), &did); code != 200 || did.Before != nil {
		t.Fatalf("%d %+v", code, did)
	}
	if e := f.details(t, file); e.VineID != f.vol*1000+4 || e.Title != "Part 4" {
		t.Errorf("after the pick: %+v", e)
	}

	// The volume of its own, by its address.
	var c2 admin.IssueChoices
	if code := call(t, f.srv, "GET", at+fmt.Sprintf("?address=https://comicvine.gamespot.com/saga-the-extra-1/4000-%d/", f.extra*1000+1), "", &c2); code != 200 ||
		c2.Suggest != f.extra*1000+1 || c2.Picked == nil || c2.Picked.IssueID != f.vol*1000+4 || c2.Volume == nil || c2.Volume.Name != "Saga: The Extra" || !c2.ByHand {
		t.Fatalf("%d %+v", code, c2)
	}
	if code := call(t, f.srv, "PUT", at, fmt.Sprintf(`{"volume_id":%d,"issue_id":%d}`, f.extra, f.extra*1000+1), &did); code != 200 || did.Before == nil || did.Before.IssueID != f.vol*1000+4 {
		t.Fatalf("%d %+v", code, did)
	}
	want := func(when string) {
		t.Helper()
		if e := f.details(t, file); e.VineID != f.extra*1000+1 || e.Title != "Saga: The Extra" {
			t.Errorf("%s: %+v", when, e)
		}
	}
	want("a book is called what its volume is")
	if err := f.srv.Enrichment.Pick(f.saga, f.vol); err != nil {
		t.Fatal(err)
	}
	want("after another match")
	// Away for one scan.
	p := filepath.Join(f.root, "saga 2012 digital", file)
	if err := os.Rename(p, p+".away"); err != nil {
		t.Fatal(err)
	}
	f.scan(t)
	if err := os.Rename(p+".away", p); err != nil {
		t.Fatal(err)
	}
	f.scan(t)
	want("away for a scan")
	if err := f.srv.Enrichment.NoMatch(f.saga); err != nil {
		t.Fatal(err)
	}
	want("without a match")
	if err := f.srv.Enrichment.Pick(f.saga, f.vol); err != nil {
		t.Fatal(err)
	}

	if code := call(t, f.srv, "DELETE", at, "", nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	if e := f.details(t, file); e.VineID != 0 || e.Title != "" {
		t.Errorf("taken back: %+v", e)
	}
	if code := call(t, f.srv, "DELETE", at, "", nil); code != http.StatusNotFound {
		t.Errorf("twice: %d", code)
	}

	// None of them, for one that got the wrong one, and back.
	second := "/comics/" + pathToID("saga 2012 digital/Saga 002.cbz") + "/match"
	if code := call(t, f.srv, "PUT", second, `{"issue_id":0}`, nil); code != 200 {
		t.Fatal(code)
	}
	if e := f.details(t, "Saga 002.cbz"); e.VineID != 0 || e.Title != "" {
		t.Errorf("none: %+v", e)
	}
	if code := call(t, f.srv, "DELETE", second, "", nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	if e := f.details(t, "Saga 002.cbz"); e.Title != "Part 2" {
		t.Errorf("its match's again: %+v", e)
	}

	for body, want := range map[string]int{`{"volume_id":1,"issue_id":99}`: 409, `{"issue_id":5}`: 400, `x`: 400} {
		if code := call(t, f.srv, "PUT", at, body, nil); code != want {
			t.Errorf("%s: %d", body, code)
		}
	}
	if code := call(t, f.srv, "GET", at+"?address=hello", "", nil); code != 400 {
		t.Errorf("no address: %d", code)
	}
	if code := call(t, f.srv, "GET", "/comics/nope/match", "", nil); code != 404 {
		t.Errorf("no comic: %d", code)
	}
}

// Tasks 379 and 403.
func TestTheSameSeriesTwiceAndItsName(t *testing.T) {
	f := newPickFixture(t)
	at := "/series/" + f.saga + "/"
	var d admin.MatchInfo
	get := func() admin.MatchInfo {
		t.Helper()
		d = admin.MatchInfo{}
		if code := call(t, f.srv, "GET", at+"details", "", &d); code != 200 {
			t.Fatal(code)
		}
		return d
	}
	if get(); d.Name != "Saga" || !d.CanPick || len(d.SameAs) != 0 {
		t.Fatalf("%+v", d)
	}
	name := func() string {
		t.Helper()
		s, err := f.srv.Store.GetSeries(f.saga)
		if err != nil {
			t.Fatal(err)
		}
		return s.Name
	}
	was := name()
	answer := func(a string, want int) {
		t.Helper()
		if code := call(t, f.srv, "POST", at+"match-name", `{"answer":"`+a+`"}`, nil); code != want {
			t.Errorf("%s: %d", a, code)
		}
	}
	answer("yes", 204)
	if name() != "Saga" || get().Name != "" {
		t.Errorf("taken: %s, offered %q", name(), d.Name)
	}
	f.scan(t)
	if name() != "Saga" {
		t.Errorf("after a scan: %s", name())
	}
	if _, err := os.Stat(filepath.Join(f.root, "saga 2012 digital")); err != nil {
		t.Error("the folder keeps its name:", err)
	}
	answer("undo", 204)
	if name() != was || get().Name != "" {
		t.Errorf("back: %s, offered %q", name(), d.Name)
	}
	answer("undo", 409)
	answer("yes", 409)
	answer("maybe", 400)

	tagged(t, f.root, "Saga Digital/Saga 001.cbz", "")
	f.scan(t)
	all, _ := f.srv.Store.ListSeries()
	for _, s := range all {
		if s.ID != f.saga {
			if err := f.srv.Enrichment.Pick(s.ID, f.vol); err != nil {
				t.Fatal(err)
			}
			if get(); len(d.SameAs) != 1 || d.SameAs[0].ID != s.ID || d.SameAs[0].Name != s.Name {
				t.Errorf("%+v", d.SameAs)
			}
		}
	}
	if len(all) != 2 {
		t.Errorf("%d series", len(all))
	}
	other := d.SameAs[0].ID
	if err := f.srv.Store.SetSeriesHidden([]string{other}, true); err != nil {
		t.Fatal(err)
	}
	if get(); len(d.SameAs) != 0 {
		t.Errorf("a hidden series is named: %+v", d.SameAs)
	}
}

// Tasks 381 and 421.
func TestWhatEachChoiceFits(t *testing.T) {
	site := &testvine.Site{}
	old := site.Add("Saga", 2012, 3, "Image")
	site.AddIssues(old, 2)
	site.Vols[old-1].Description = "Two soldiers from opposite sides of a war fall in love."
	other := site.Add("Saga", 2012, 3, "Elsewhere")
	site.AddIssues(other, 3)
	root := t.TempDir()
	for i := 1; i <= 3; i++ {
		tagged(t, root, fmt.Sprintf("Saga/Saga %03d.cbz", i), "")
	}
	tagged(t, root, "Saga/Saga Annual 001.cbz", "")
	srv := newTestServer(t)
	if err := ScanLibrary([]string{root}, srv.Store, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	srv.Enrichment = enrichment.NewWorker(srv.Store, site.Client(t))
	srv.Admin = &admin.Admin{Store: srv.Store, Vine: srv.Enrichment}
	srv.Enrichment.Start()
	defer srv.Enrichment.Stop()
	id := onlySeries(t, srv)
	type list struct{ Items []admin.ReviewItem }
	eventually(t, "the lists of the choices", func() bool {
		var l list
		call(t, srv, "GET", "/review", "", &l)
		return len(l.Items) == 1 && len(l.Items[0].Candidates) == 2 && l.Items[0].Candidates[0].Of > 0 && l.Items[0].Candidates[1].Of > 0
	})
	var hits []admin.VolumeHit
	call(t, srv, "GET", "/review/search?q=Saga&series="+id, "", &hits)
	for _, h := range hits {
		switch h.Publisher {
		case "Image":
			if h.Fits != 2 || h.Of != 3 || h.Description != site.Vols[old-1].Description {
				t.Errorf("%+v", h)
			}
		default:
			if h.Fits != 3 || h.Of != 3 || h.Description != "" {
				t.Errorf("%+v", h)
			}
		}
	}
	if len(hits) != 2 {
		t.Errorf("%d choices", len(hits))
	}
}

package server

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// sagaInTwo is one series in two folders, each with annuals of its own.
func sagaInTwo(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	comic(t, root, "Saga (2012)/Saga 001 (2012).cbz", "2012-03")
	comic(t, root, "Saga (2012)/Saga 002 (2012).cbz", "2012-04")
	comic(t, root, "Saga (2012)/Saga 005 (2012).cbz", "2012-08")
	comic(t, root, "Saga new ones/Saga 003 (2012).cbz", "2012-05")
	comic(t, root, "Saga new ones/Saga 004 (2012).cbz", "2012-07")
	comic(t, root, "Saga new ones/Saga 006 (2013).cbz", "2013-01")
	comic(t, root, "Saga new ones/Annual/Saga Annual 001 (2012).cbz", "2012-07")
	comic(t, root, "Nova (2015)/Nova 001 (2015).cbz", "2015-11")
	srv := joinServer(t)
	scan(t, srv, root)
	fillRows(t, srv.Store)
	// What fillRows typed isn't about order.
	mustExec(t, srv.Store, `UPDATE issues SET number = CAST(substr(filename, 6, 3) AS INTEGER) WHERE filename NOT LIKE '%Annual%'`,
		`UPDATE issues SET format = ''`,
		`UPDATE issue_enrichment SET title = ''`)
	scan(t, srv, root)
	return srv, root
}

const sagaNew = "saga-new-ones"

func TestTwoFoldersBecomeOneSeriesAndBack(t *testing.T) {
	srv, root := sagaInTwo(t)
	if d := detail(t, srv, sagaNew); len(d.Issues) != 4 {
		t.Fatalf("before: %v", names(d.Issues))
	}
	before := dumpRows(t, srv.Store)
	old := detail(t, srv, sagaNew)

	mustExec(t, srv.Store, `UPDATE series SET updated_at = '2001-01-01 00:00:00'`, `UPDATE queues SET updated_at = '2001-01-01 00:00:00'`,
		`UPDATE collections SET updated_at = '2001-01-01 00:00:00'`)
	if code := call(t, srv, "PUT", "/library/"+sagaNew+"/joined-to", `{"series_id": "saga-2012"}`, nil); code != http.StatusNoContent {
		t.Fatalf("join = %d", code)
	}
	want := []string{"Saga 001 (2012)", "Saga 002 (2012)", "Saga 003 (2012)", "Saga 004 (2012)", "Saga 005 (2012)", "Saga 006 (2013)", "Saga Annual 001 (2012)*"}
	check := func(when string) {
		t.Helper()
		d := detail(t, srv, "saga-2012")
		if got := names(d.Issues); !reflect.DeepEqual(got, want) || d.IssueCount != 7 {
			t.Fatalf("%s: %d issues %v, want %v", when, d.IssueCount, got, want)
		}
		if len(d.Joined) != 1 || d.Joined[0].ID != sagaNew || len(d.AnnualSeries) != 1 {
			t.Fatalf("%s: joined %+v, annuals %+v", when, d.Joined, d.AnnualSeries)
		}
		three := d.Issues[2]
		if three.JoinedSeriesID != sagaNew || three.LibraryFolder != filepath.Join(root, "Saga new ones") || three.ID != old.Issues[0].ID || *three.CurrentPage != 3 {
			t.Fatalf("%s: %+v", when, three)
		}
		var sync SyncResponse
		call(t, srv, "GET", "/sync?since=0", "", &sync)
		if !reflect.DeepEqual(slices.Sorted(slices.Values(sync.SeriesIDs)), []string{"nova-2015", "saga-2012"}) || len(sync.Series) != 2 {
			t.Fatalf("%s: sync %v", when, sync.SeriesIDs)
		}
	}
	check("joined")
	var delta SyncResponse
	call(t, srv, "GET", "/sync?since=1000000000000", "", &delta)
	if len(delta.Series) != 1 || delta.Series[0].ID != "saga-2012" || len(delta.Queues) != 1 || len(delta.Series[0].Joined) != 1 {
		t.Fatalf("devices hear of %d series and %d queues", len(delta.Series), len(delta.Queues))
	}
	if n, err := srv.Store.TuckedAnnuals(); n != 1 || err != nil {
		t.Errorf("%d folders of annuals inside others, %v", n, err)
	}
	for range 2 {
		scan(t, srv, root)
		check("after a scan")
	}
	if body := get(srv.NewRouter(), "/opds/series/saga-2012").Body.String(); strings.Count(body, "<entry>") != 7 ||
		strings.Index(body, "003") > strings.Index(body, "005") {
		t.Errorf("the catalog: %s", body)
	}

	// The folders of both go and come back: a drive that was away.
	away := filepath.Join(t.TempDir(), "away")
	for _, folder := range []string{"Saga new ones", "Saga (2012)"} {
		if err := os.Rename(filepath.Join(root, folder), away); err != nil {
			t.Fatal(err)
		}
		scan(t, srv, root)
		if err := os.Rename(away, filepath.Join(root, folder)); err != nil {
			t.Fatal(err)
		}
		scan(t, srv, root)
		check(folder + " came back")
	}

	if code := call(t, srv, "DELETE", "/library/"+sagaNew+"/joined-to", "", nil); code != http.StatusNoContent {
		t.Fatalf("undo = %d", code)
	}
	if after := dumpRows(t, srv.Store); after != before {
		t.Errorf("taken apart, the library isn't what it was:\n%s\nwas\n%s", after, before)
	}
	if now := detail(t, srv, sagaNew); !reflect.DeepEqual(now, old) {
		t.Errorf("%+v\nwas %+v", now, old)
	}
	if code := call(t, srv, "DELETE", "/library/"+sagaNew+"/joined-to", "", nil); code != http.StatusNotFound {
		t.Errorf("undo twice = %d", code)
	}
}

// Undo right after also gives back what was joined before that, and a choice to
// keep annuals apart.
func TestJoinedSeriesGoAlong(t *testing.T) {
	srv, root := sagaInTwo(t)
	st := srv.Store
	join := func(id, into string) {
		t.Helper()
		if err := st.ShowTogether(id, into); err != nil {
			t.Fatalf("%s into %s: %v", id, into, err)
		}
	}
	annual := sagaNew + "--annual"
	if err := st.SetAnnualParent(annual, ""); err != nil {
		t.Fatal(err)
	}
	before := dumpRows(t, st)
	join(annual, "nova-2015")
	one := dumpRows(t, st)
	join("nova-2015", sagaNew)
	two := dumpRows(t, st)
	join(sagaNew, "saga-2012")
	scan(t, srv, root)
	if d := detail(t, srv, "saga-2012"); len(d.Issues) != 8 || len(d.Joined) != 3 {
		t.Fatalf("%v, joined %v", names(d.Issues), d.Joined)
	}
	for _, step := range []struct{ id, want string }{{sagaNew, two}, {"nova-2015", one}, {annual, before}} {
		if err := st.ShowApart(step.id); err != nil {
			t.Fatal(err)
		}
		if err := LinkAnnuals(st); err != nil {
			t.Fatal(err)
		}
		if got := dumpRows(t, st); got != step.want {
			t.Fatalf("%s taken out:\n%s\nwant\n%s", step.id, got, step.want)
		}
	}
}

func TestWhatCantBeJoined(t *testing.T) {
	srv, _ := sagaInTwo(t)
	annual := sagaNew + "--annual"
	if err := srv.Store.SetSeriesHidden([]string{"nova-2015"}, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, body string
		want     int
	}{
		{"saga-2012", `{"series_id": "saga-2012"}`, 409},
		{annual, `{"series_id": "saga-2012"}`, 409}, // shown inside another
		{"saga-2012", `{"series_id": "` + annual + `"}`, 409},
		{"nova-2015", `{"series_id": "saga-2012"}`, 409}, // hidden
		{"saga-2012", `{"series_id": "nova-2015"}`, 409},
		{"saga-2012", `{"series_id": "nobody"}`, 404},
		{"nobody", `{"series_id": "saga-2012"}`, 404},
		{"saga-2012", `{}`, 400},
	} {
		if code := call(t, srv, "PUT", "/library/"+c.id+"/joined-to", c.body, nil); code != c.want {
			t.Errorf("%s with %s = %d, want %d", c.id, c.body, code, c.want)
		}
	}
	// An annual put in the series that was joined goes where that one is shown,
	// and leaves with it.
	if err := srv.Store.ShowTogether(sagaNew, "saga-2012"); err != nil {
		t.Fatal(err)
	}
	if code := call(t, srv, "PUT", "/library/"+annual+"/annual-of", `{"series_id": "`+sagaNew+`"}`, nil); code != 204 {
		t.Fatalf("annual = %d", code)
	}
	if d := detail(t, srv, "saga-2012"); len(d.AnnualSeries) != 1 {
		t.Fatalf("annuals = %v", d.AnnualSeries)
	}
	if code := call(t, srv, "PUT", "/library/"+sagaNew+"/annual-of", `{"series_id": null}`, nil); code != 400 {
		t.Errorf("a joined series is no annual: %d", code)
	}
	call(t, srv, "DELETE", "/library/"+sagaNew+"/joined-to", "", nil)
	if d := detail(t, srv, sagaNew); len(d.AnnualSeries) != 1 || len(d.Issues) != 4 {
		t.Fatalf("annuals = %v", d.AnnualSeries)
	}
}

func TestJoinRuns(t *testing.T) {
	run := func(list ...string) (out []IssueResponse) {
		for _, i := range list {
			number, date, _ := strings.Cut(i, "@")
			out = append(out, IssueResponse{ID: i, Number: number, CoverDate: date})
		}
		return out
	}
	for name, c := range map[string]struct{ a, b, want string }{
		"by number":           {"1 2 5", "3 4 6", "1 2 3 4 5 6"},
		"one after the other": {"31 32", "1 2", "1 2 31 32"},
		"decimals and halves": {"1 2", "½ 1.5 -1", "½ 1 1.5 -1 2"},
		"no number stays put": {"1 x 3", "y 2", "y 1 x 2 3"},
		"numbers began again": {"1@2016-01 2@2016-02 3@2016-03", "1@2011-01 2@2011-02", "1@2011-01 2@2011-02 1@2016-01 2@2016-02 3@2016-03"},
		"again, no dates":     {"1 2", "1 2 3", "1 2 1 2 3"},
		"one is there twice":  {"1 2 3", "3 4 5", "1 2 3 3 4 5"},
		"nothing to add":      {"1 2", "", "1 2"},
	} {
		var got []string
		for _, i := range joinRuns(run(strings.Fields(c.a)...), run(strings.Fields(c.b)...)) {
			got = append(got, i.ID)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %v, want %s", name, got, c.want)
		}
	}
}

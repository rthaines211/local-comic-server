package admin

import (
	"encoding/json"
	"net/url"
	"strconv"
	"testing"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
	"github.com/rthaines211/gutter-server/store"
)

func TestAPersonFindsASeriesWithACommonName(t *testing.T) {
	e := newKeyEnv(t)
	site := &testvine.Site{}
	dc2016, dc2011 := site.AddBatmen()
	runner := site.Add("Blade Runner 2019", 2019, 12, "Titan")
	e.a.Vine = enrichment.NewWorker(e.st, site.Client(t))
	must(t, e.st.UpsertSeries(store.Series{ID: "b", Name: "Batman (2016)", FolderPath: "/b", IssueCount: 50}))
	must(t, e.st.UpsertSeries(store.Series{ID: "plain", Name: "Batman", FolderPath: "/plain", IssueCount: 5}))
	search := func(q, series string) []VolumeHit {
		t.Helper()
		w := e.do("GET", "/review/search?q="+url.QueryEscape(q)+"&series="+series, "")
		var hits []VolumeHit
		if err := json.Unmarshal(w.Body.Bytes(), &hits); err != nil || len(hits) == 0 {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
		return hits
	}

	hits := search("Batman", "b")
	if hits[0].VolumeID != strconv.Itoa(dc2016) || !hits[0].Likely {
		t.Errorf("first for Batman (2016) = %+v", hits[0])
	}
	if len(site.Asked) != 1 {
		t.Errorf("requests: %q", site.Asked)
	}
	// Every Batman is offered, and not the rest of the page: an app draws a
	// cover for each.
	if last := hits[len(hits)-1]; len(hits) != 72 || last.Name != "Batman" {
		t.Errorf("%d answers, the last %+v", len(hits), last)
	}

	for _, c := range []struct {
		q, series string
		want      int
	}{
		// A folder without a year: typing the year finds it.
		{"Batman 2016", "plain", dc2016},
		{"batman (2016)", "plain", dc2016},
		{"Batman 2016", "", dc2016},
		// The typed year is the one meant, whatever the folder says.
		{"Batman (2011)", "b", dc2011},
		// A year can be part of the name.
		{"Blade Runner 2019", "plain", runner},
	} {
		if hits := search(c.q, c.series); hits[0].VolumeID != strconv.Itoa(c.want) {
			t.Errorf("%q for %q: first = %+v, want %d", c.q, c.series, hits[0], c.want)
		}
	}
}

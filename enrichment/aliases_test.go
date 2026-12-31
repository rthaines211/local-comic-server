package enrichment_test

import (
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
)

// Task 367: a folder can have one of a series' other names.
func TestASeriesIsFoundByAnotherOfItsNames(t *testing.T) {
	titan := func(site *testvine.Site) int {
		id := site.Add("Attack on Titan", 2012, 34, "Kodansha")
		site.Vols[id-1].Aliases = []string{"Shingeki no Kyojin", "AoT"}
		site.Add("Kyojin no Hoshi", 1966, 19, "Elsewhere")
		return id
	}
	w := enrichment.Wanted{Name: "Shingeki no Kyojin", Year: 2012, YearNamed: true, Issues: 20}
	for _, c := range []struct {
		why   string
		more  func(*testvine.Site)
		w     func(*enrichment.Wanted)
		auto  bool
		first bool
	}{
		{"the year agrees and nothing else has the name", nil, nil, true, true},
		{"no year to go by", nil, func(w *enrichment.Wanted) { w.Year, w.YearNamed = 0, false }, false, true},
		{"another year", nil, func(w *enrichment.Wanted) { w.Year = 2020 }, false, true},
		{"more issues than it has", nil, func(w *enrichment.Wanted) { w.Issues = 40 }, false, true},
		{"the comics say another publisher", nil, func(w *enrichment.Wanted) { w.Publisher = "Marvel" }, false, true},
		{"another one is really called that", func(s *testvine.Site) { s.Add("Shingeki no Kyojin", 2012, 34, "Elsewhere") }, nil, true, false},
		{"another one is called that, of an earlier year", func(s *testvine.Site) { s.Add("Shingeki no Kyojin", 1999, 34, "Elsewhere") }, nil, false, true},
		{"another has the name too", func(s *testvine.Site) {
			id := s.Add("Titans", 2012, 34, "Elsewhere")
			s.Vols[id-1].Aliases = []string{"Shingeki no Kyojin"}
		}, nil, false, true},
	} {
		site := &testvine.Site{}
		right := titan(site)
		if c.more != nil {
			c.more(site)
		}
		want := w
		if c.w != nil {
			c.w(&want)
		}
		vols, err := site.Client(t).SearchVolumes(want.Name)
		if err != nil {
			t.Fatal(err)
		}
		d := enrichment.Match(want, vols)
		var got comicvine.Volume
		if d.Auto {
			got = d.Volume
		} else if len(d.Candidates) > 0 {
			got = d.Candidates[0]
		}
		if d.Auto != c.auto || (got.ID == right) != c.first {
			t.Errorf("%s: by itself %v, %+v", c.why, d.Auto, got)
		}
	}
}

// Another name must not get in the way of the volume that is really called that,
// unless the year in the folder's name says so.
func TestAnotherNameDoesNotOutdoTheRealOne(t *testing.T) {
	site := &testvine.Site{}
	batman := site.Add("Batman", 2016, 163, "DC Comics")
	det := site.Add("Detective Comics", 2011, 52, "DC Comics")
	site.Vols[det-1].Aliases = []string{"Batman"}
	vols, err := site.Client(t).SearchVolumes("Batman")
	if err != nil {
		t.Fatal(err)
	}
	if d := enrichment.Match(enrichment.Wanted{Name: "Batman", Year: 2016, YearNamed: true, Issues: 20}, vols); !d.Auto || d.Volume.ID != batman {
		t.Errorf("2016: %+v", d)
	}
	if d := enrichment.Match(enrichment.Wanted{Name: "Batman", Year: 2011, YearNamed: true, Issues: 20}, vols); d.Auto {
		t.Errorf("2011 matched %+v", d.Volume)
	}
}

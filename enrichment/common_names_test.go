package enrichment_test

import (
	"encoding/json"
	"testing"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/internal/testvine"
)

func TestMatchingByItselfWithCommonNames(t *testing.T) {
	site := &testvine.Site{}
	dc2016, dc2011 := site.AddBatmen()
	wolverine := site.Add("Wolverine", 1982, 4, "Marvel")
	site.Add("Wolverine", 1988, 189, "Marvel")
	site.Add("Wolverine", 2003, 90, "Marvel")
	annual := site.Add("Batman Annual", 2016, 4, "DC Comics")
	site.Add("Batman Annual", 1961, 28, "DC Comics")
	saga := site.Add("Saga", 2012, 72, "Image")
	site.Add("Saga", 2013, 11, "Elsewhere")
	girls := site.Add("Paper Girls", 2015, 30, "Image")
	twin := site.Add("Nightwing", 2016, 118, "DC Comics")
	site.Add("Nightwing", 2016, 80, "Elsewhere")
	client := site.Client(t)

	for _, c := range []struct {
		name         string
		year, issues int
		named        bool
		want         int
		auto         bool
	}{
		{"Batman", 2016, 50, true, dc2016, true},
		{"Batman", 2011, 52, true, dc2011, true},
		{"Wolverine", 1982, 4, true, wolverine, true},
		{"Batman Annual", 2016, 2, true, annual, true},
		{"Saga", 2012, 54, true, saga, true},
		{"Paper Girls", 2015, 30, true, girls, true},
		// The right one is there, but it isn't certain: a person is asked.
		{"Batman", 2016, 170, true, dc2016, false}, // more issues than ComicVine has
		{"Nightwing", 2016, 50, true, twin, false}, // two of the year
		{"Batman", 2016, 50, false, dc2016, false}, // the year of an issue, perhaps
		{"Batman", 0, 50, false, 1, false},         // no year at all
	} {
		vols, err := client.SearchVolumes(c.name)
		if err != nil {
			t.Fatal(err)
		}
		d := enrichment.Match(enrichment.Wanted{Name: c.name, Year: c.year, YearNamed: c.named, Issues: c.issues}, vols)
		got := d.Volume
		if !d.Auto {
			got = d.Candidates[0]
		}
		if d.Auto != c.auto || got.ID != c.want {
			t.Errorf("%s (%d, %v), %d issues: by itself %v, %+v", c.name, c.year, c.named, c.issues, d.Auto, got)
		}
	}
	if len(site.Asked) != 6 { // one a name: the rest came from the cache
		t.Errorf("%d requests: %q", len(site.Asked), site.Asked)
	}
}

func TestTyped(t *testing.T) {
	known := &enrichment.Wanted{Name: "x", Year: 1999, Issues: 7}
	for q, want := range map[string]string{
		"Batman":          `[Batman 1999]`,
		"Batman 2016":     `[Batman 2016 1999][Batman 2016]`,
		"Batman (2016)":   `[Batman 2016]`,
		"Spider-Man 2099": `[Spider-Man 2099 1999]`,
		"1984":            `[1984 1999]`,
		"2000 AD":         `[2000 AD 1999]`,
	} {
		got := ""
		for _, w := range enrichment.Typed(q, known) {
			y, _ := json.Marshal(w.Year)
			got += "[" + w.Name + " " + string(y) + "]"
			if w.Issues != 7 {
				t.Errorf("%s: issues %d", q, w.Issues)
			}
		}
		if got != want {
			t.Errorf("%s = %s, want %s", q, got, want)
		}
	}
	if got := enrichment.Typed("Batman", nil); got != nil {
		t.Errorf("nothing to go by = %+v", got)
	}
}

// A second page is only asked for when one name fills the first.
func TestANameThatFillsAPage(t *testing.T) {
	for n, want := range map[int]int{99: 1, 100: 2, 120: 2, 350: 3} {
		site := &testvine.Site{}
		for range n {
			site.Add("Heroes", 1990, 1, "Elsewhere")
		}
		site.Add("Heroes Annual", 1990, 1, "Elsewhere")
		vols, err := site.Client(t).SearchVolumes("heroes")
		if err != nil || len(site.Asked) != want || len(vols) != min(n+1, 300) {
			t.Errorf("%d: %d volumes in %d requests, %v", n, len(vols), len(site.Asked), err)
		}
	}
}

// Tasks 118 and 119: another way to write a name isn't another name.
func TestMatchingByItselfWithNamesWrittenAnotherWay(t *testing.T) {
	site := &testvine.Site{}
	sandman := site.Add("The Sandman", 1989, 75, "DC Comics")
	lodz := site.Add("Łódź", 2019, 4, "Timof")
	client := site.Client(t)
	for _, c := range []struct {
		name, ask    string
		year, issues int
		want         int
	}{{"Sandman, The", "The Sandman", 1989, 75, sandman}, {"Lodz", "Łódź", 2019, 4, lodz}} {
		vols, err := client.SearchVolumes(c.ask)
		if err != nil {
			t.Fatal(err)
		}
		if d := enrichment.Match(enrichment.Wanted{Name: c.name, Year: c.year, YearNamed: true, Issues: c.issues}, vols); !d.Auto || d.Volume.ID != c.want {
			t.Errorf("%s: %+v", c.name, d)
		}
	}
}

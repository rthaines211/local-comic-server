package enrichment

import (
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
)

func ids(vols []comicvine.Volume) []int {
	var out []int
	for _, v := range vols {
		out = append(out, v.ID)
	}
	return out
}

// In ComicVine's own order, for a folder "Absolute Batman (2024)" of 28 comics.
var absoluteBatman = []comicvine.Volume{
	vol(1, "Absolute Batman", 2025, 3),  // DC, collected
	vol(2, "Absolute Batman", 2025, 2),  // Crew
	vol(3, "Absolute Batman", 2025, 3),  // Urban Comics
	vol(4, "Absolute Batman", 2024, 25), // DC, the series
	vol(5, "Absolute Batman 2025 Annual", 2025, 1),
}

func TestTheRightYearAndTheMostIssuesComeFirst(t *testing.T) {
	d := Match(Wanted{Name: "Absolute Batman", Year: 2024, YearNamed: true, Issues: 28}, absoluteBatman)
	if d.Auto {
		t.Fatal("matched by itself, with fewer issues than the series has")
	}
	if got := ids(d.Candidates); len(got) != 5 || got[0] != 4 || got[1] != 1 || got[2] != 3 || got[3] != 2 || got[4] != 5 {
		t.Errorf("order = %v, want [4 1 3 2 5]", got)
	}
	if absoluteBatman[0].ID != 1 {
		t.Error("Match reordered its caller's list")
	}
}

// The right one used to be cut off when five others tied with it.
func TestTheLikeliestSurvivesTheCut(t *testing.T) {
	var vols []comicvine.Volume
	for i := range 7 {
		vols = append(vols, vol(10+i, "Absolute Batman", 2025, 3))
	}
	d := Match(Wanted{Name: "Absolute Batman", Year: 2024, YearNamed: true, Issues: 28}, append(vols, absoluteBatman[3]))
	if len(d.Candidates) != 5 || d.Candidates[0].ID != 4 {
		t.Errorf("candidates = %v", ids(d.Candidates))
	}
}

func TestFit(t *testing.T) {
	w := Wanted{Name: "Batman", Year: 2016, Issues: 50}
	for _, c := range []struct {
		why           string
		better, worse Facts
	}{
		{"the exact year over the year before", Facts{"Batman", 2016, 50, "", false, nil}, Facts{"Batman", 2015, 50, "", false, nil}},
		{"the exact year over the year after", Facts{"Batman", 2016, 50, "", false, nil}, Facts{"Batman", 2017, 90, "", false, nil}},
		{"the exact year and nearly enough over a year off and enough", Facts{"Batman", 2016, 45, "", false, nil}, Facts{"Batman", 2017, 60, "", false, nil}},
		{"a year off and enough over the exact year and hardly any", Facts{"Batman", 2015, 60, "", false, nil}, Facts{"Batman", 2016, 3, "", false, nil}},
		{"more of the issues when none has them all", Facts{"Batman", 2016, 40, "", false, nil}, Facts{"Batman", 2016, 12, "", false, nil}},
		{"the name over the year", Facts{"Batman", 1940, 715, "", false, nil}, Facts{"Batman Beyond", 2016, 50, "", false, nil}},
	} {
		if w.Fit(c.better) <= w.Fit(c.worse) {
			t.Errorf("%s: %d, %d", c.why, w.Fit(c.better), w.Fit(c.worse))
		}
	}
	if w.Fit(Facts{"Batman", 2016, 50, "", false, nil}) != w.Fit(Facts{"Batman", 2016, 130, "", false, nil}) {
		t.Error("more issues than the series has count against a volume")
	}
	if (Wanted{Name: "Batman"}).Fit(Facts{Name: "Batman"}) <= 0 {
		t.Error("a series without a year or issues")
	}
}

func TestOnlyAClearFirstIsPointedOut(t *testing.T) {
	w := Wanted{Name: "Absolute Batman", Year: 2024, Issues: 28}
	right := Facts{"Absolute Batman", 2024, 25, "", false, nil}
	for _, c := range []struct {
		why  string
		w    Wanted
		list []Facts
		want bool
	}{
		{"far ahead", w, []Facts{right, {"Absolute Batman", 2025, 3, "", false, nil}}, true},
		{"on its own", w, []Facts{right}, true},
		{"the year alone tells them apart", w, []Facts{{"Absolute Batman", 2024, 30, "", false, nil}, {"Absolute Batman", 2025, 30, "", false, nil}}, true},
		{"two alike", w, []Facts{right, right}, false},
		{"nearly alike", w, []Facts{right, {"Absolute Batman", 2024, 22, "", false, nil}}, false},
		{"another name", w, []Facts{{"Absolute Batman Annual", 2024, 28, "", false, nil}}, false},
		{"another year", w, []Facts{{"Absolute Batman", 2012, 28, "", false, nil}}, false},
		{"hardly any of the issues", w, []Facts{{"Absolute Batman", 2024, 3, "", false, nil}}, false},
		{"no year known, two of the name", Wanted{Name: "Batman", Issues: 50}, []Facts{{"Batman", 1940, 715, "", false, nil}, {"Batman", 2016, 130, "", false, nil}}, false},
		{"none", w, nil, false},
	} {
		if got := Clear(c.w, c.list); got != c.want {
			t.Errorf("%s = %v", c.why, got)
		}
	}
}

// A volume a year off with enough issues used to be applied without asking,
// though the one of the right year was only a little short.
func TestNoAutoOverALikelierVolume(t *testing.T) {
	d := Match(Wanted{Name: "Absolute Batman", Year: 2024, YearNamed: true, Issues: 28}, []comicvine.Volume{
		vol(1, "Absolute Batman", 2025, 30),
		vol(4, "Absolute Batman", 2024, 25),
	})
	if d.Auto || d.Candidates[0].ID != 4 {
		t.Errorf("got %+v", d)
	}
}

// Everything matched without asking still meets the older rule, which this
// repeats: full agreement, and 50 points ahead of every other. The one exception
// is a year one off from the folder's, with more issues to spare.
func TestAutoIsNeverLessCareful(t *testing.T) {
	names := []string{"Batman", "Batman Beyond"}
	var pool []comicvine.Volume
	for _, n := range names {
		for _, y := range []int{0, 2010, 2015, 2016, 2017} {
			for _, c := range []int{0, 3, 45, 50, 90} {
				pool = append(pool, vol(len(pool)+1, n, y, c))
			}
		}
	}
	autos := 0
	for _, year := range []int{0, 2016} {
		for _, a := range pool {
			for _, b := range pool {
				if a.ID == b.ID {
					continue
				}
				d := Match(Wanted{Name: "Batman", Year: year, YearNamed: year > 0, Issues: 50}, []comicvine.Volume{a, b})
				if !d.Auto {
					continue
				}
				autos++
				other := a
				if d.Volume.ID == a.ID {
					other = b
				}
				need := autoThresholdWithYear
				if year == 0 {
					need = autoThresholdNoYear
				}
				s := score("Batman", year, 50, d.Volume)
				byYear := d.Volume.StartYear == year && other.StartYear != year && other.StartYear > 0 &&
					d.Volume.CountOfIssues < other.CountOfIssues
				if s < need || s-score("Batman", year, 50, other) < autoMargin && !byYear {
					t.Fatalf("%d: %+v over %+v", year, d.Volume, other)
				}
			}
		}
	}
	if autos == 0 {
		t.Fatal("nothing was matched by itself")
	}
}

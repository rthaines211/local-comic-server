package enrichment

import (
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
)

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"Batman (2016)":            "batman",
		"Saga":                     "saga",
		"East of West Vol. 2":      "east of west",
		"Paper Girls v3":           "paper girls",
		"Ms. Marvel: Beyond Limit": "ms marvel beyond limit",
		"  Hellboy   ":             "hellboy",
		"Łódź (2019)":              "lodz",
		"Œdipus":                   "oedipus",
		"Sandman, The (1989)":      "sandman",
		"Schtroumpfs, Les":         "les schtroumpfs",
	}
	for in, want := range cases {
		if got := NormalizeName(in); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeIssueNumber(t *testing.T) {
	cases := map[string]string{
		"004": "4", "1": "1", "0": "0", "1.5": "1.5", "001.5": "1.5", "½": "0.5", " 12 ": "12",
	}
	for in, want := range cases {
		if got := NormalizeIssueNumber(in); got != want {
			t.Errorf("NormalizeIssueNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func vol(id int, name string, year, count int) comicvine.Volume {
	return comicvine.Volume{ID: id, Name: name, StartYear: year, CountOfIssues: count}
}

func TestMatchAutoOnExactAgreement(t *testing.T) {
	d := Match(Wanted{Name: "Batman (2016)", Year: 2016, YearNamed: true, Issues: 50}, []comicvine.Volume{
		vol(1, "Batman", 2016, 130),
		vol(2, "Batman Beyond", 2016, 50),
	})
	if !d.Auto || d.Volume.ID != 1 {
		t.Fatalf("expected auto-match on volume 1, got %+v", d)
	}
}

func TestMatchAmbiguousGoesToReview(t *testing.T) {
	// Two volumes with the same normalized name and year: never auto.
	d := Match(Wanted{Name: "Batman", Year: 2011, YearNamed: true, Issues: 52}, []comicvine.Volume{
		vol(1, "Batman", 2011, 57),
		vol(2, "Batman", 2011, 60),
	})
	if d.Auto {
		t.Fatalf("expected review for ambiguous duplicates, got auto %+v", d)
	}
	if len(d.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %d", len(d.Candidates))
	}
}

func TestMatchYearMismatchGoesToReview(t *testing.T) {
	d := Match(Wanted{Name: "Batman", Year: 2016, YearNamed: true, Issues: 50}, []comicvine.Volume{
		vol(1, "Batman", 1940, 715),
	})
	if d.Auto {
		t.Fatalf("expected review when year disagrees by decades, got auto")
	}
}

func TestMatchCandidateWithFewerIssuesNotAuto(t *testing.T) {
	// Library has 50 issues; candidate volume only has 12 — strong negative.
	d := Match(Wanted{Name: "Batman", Year: 2016, YearNamed: true, Issues: 50}, []comicvine.Volume{
		vol(1, "Batman", 2016, 12),
	})
	if d.Auto {
		t.Fatalf("expected review when candidate has fewer issues than library")
	}
}

func TestMatchNoYearScannedStillAutoWhenUnambiguous(t *testing.T) {
	// Scanned year 0 (no ComicInfo.xml): exact name + clear margin + count ok → auto.
	d := Match(Wanted{Name: "Paper Girls", Year: 0, Issues: 10}, []comicvine.Volume{
		vol(1, "Paper Girls", 2015, 30),
		vol(2, "Paper Girls: The Animated Series Companion", 2023, 3),
	})
	if !d.Auto || d.Volume.ID != 1 {
		t.Fatalf("expected auto for unambiguous exact name without year, got %+v", d)
	}
}

func TestMatchNoResults(t *testing.T) {
	d := Match(Wanted{Name: "Zzyzx Quarterly", Year: 0, Issues: 1}, nil)
	if d.Auto || len(d.Candidates) != 0 {
		t.Fatalf("expected unmatched, got %+v", d)
	}
}

func TestMatchCapsCandidatesAtFive(t *testing.T) {
	vols := make([]comicvine.Volume, 8)
	for i := range vols {
		vols[i] = vol(i+1, "Batman", 2011, 60)
	}
	d := Match(Wanted{Name: "Batman", Year: 2011, YearNamed: true, Issues: 52}, vols)
	if len(d.Candidates) != 5 {
		t.Fatalf("expected candidates capped at 5, got %d", len(d.Candidates))
	}
}

// TestMatchEmptyNormalizedNameNeverAuto verifies that series whose names
// normalize to "" (e.g. "Vol 1", "(2016)") never trigger auto-apply, even
// when a candidate volume also normalizes to "" (which would otherwise look
// like an exact match).
func TestMatchEmptyNormalizedNameNeverAuto(t *testing.T) {
	vols := []comicvine.Volume{
		vol(1, "Vol. 2", 2016, 200), // also normalizes to ""
		vol(2, "Batman", 2016, 130),
	}
	for _, name := range []string{"Vol 1", "(2016)"} {
		d := Match(Wanted{Name: name, Year: 2016, YearNamed: true, Issues: 50}, vols)
		if d.Auto {
			t.Errorf("Match(%q): expected !Auto, got auto volume %+v", name, d.Volume)
		}
	}
}

// Task 337: with one series of that name on ComicVine, the year isn't needed.
func TestMatchNoYearOnlyOneOfTheName(t *testing.T) {
	monstress := vol(1, "Monstress", 2015, 54)
	monstress.Publisher = "Image"
	for _, c := range []struct {
		why  string
		w    Wanted
		list []comicvine.Volume
		want bool
	}{
		{"the only one found", Wanted{Name: "Monstress", Issues: 12}, []comicvine.Volume{monstress}, true},
		{"beside others", Wanted{Name: "Monstress", Issues: 12}, []comicvine.Volume{monstress, vol(2, "Monstress: Talk-Stories", 2020, 2)}, true},
		{"the comics say so too", Wanted{Name: "Monstress", Issues: 12, Publisher: "Image Comics"}, []comicvine.Volume{monstress}, true},
		{"too few issues", Wanted{Name: "Monstress", Issues: 60}, []comicvine.Volume{monstress}, false},
		{"another publisher", Wanted{Name: "Monstress", Issues: 12, Publisher: "Marvel"}, []comicvine.Volume{monstress}, false},
		{"another name", Wanted{Name: "Monstres", Issues: 12}, []comicvine.Volume{monstress}, false},
		{"The only on ComicVine", Wanted{Name: "Boys", Issues: 12}, []comicvine.Volume{vol(1, "The Boys", 2006, 72)}, false},
		{"two of the name", Wanted{Name: "Batman", Issues: 12}, []comicvine.Volume{vol(1, "Batman", 1940, 715), vol(2, "Batman", 2016, 163)}, false},
		{"collected editions", Wanted{Name: "Monstress", Issues: 3, Collected: true}, []comicvine.Volume{monstress}, false},
	} {
		if d := Match(c.w, c.list); d.Auto != c.want {
			t.Errorf("%s: %+v", c.why, d)
		}
	}
}

// Task 336.
func TestMatchAndWrittenThreeWays(t *testing.T) {
	names := []string{"Batman & Robin", "Batman + Robin", "Batman and Robin", "Batman And Robin (2011)"}
	for _, folder := range names {
		for _, theirs := range names[:3] {
			d := Match(Wanted{Name: folder, Year: 2011, YearNamed: true, Issues: 41}, []comicvine.Volume{vol(1, theirs, 2011, 41), vol(2, "Batman", 2011, 53)})
			if !d.Auto || d.Volume.ID != 1 {
				t.Errorf("%s and %s: %+v", folder, theirs, d)
			}
		}
	}
	if NormalizeName("Crossed +100") != "crossed 100" {
		t.Error(NormalizeName("Crossed +100"))
	}
}

// As ComicVine had them on 2026-12-31.
func TestBooks(t *testing.T) {
	for text, want := range map[string]bool{
		"Series of trade paperbacks collecting Saga.":                                                            true,
		"Series of deluxe hardcovers collecting Star Wars.":                                                      true,
		"Trade paperbacks collecting Transformers":                                                               true,
		"Collected editions collecting the series.":                                                              true,
		"Epic space opera by Brian K. Vaughan. Collected Editions: trade paperbacks collecting six issues each.": false,
		"Ongoing series. A trade paperback followed, collecting #1-6":                                            false,
		"The hunt for a killer who is collecting hardcovers.":                                                    false,
		"":                                    false,
		"Spanish publication of Transformers": false,
	} {
		if Books(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}

func TestNormalizeIssueNumberAlphanumeric(t *testing.T) {
	cases := map[string]string{
		"0a":  "0A",
		"00a": "0A",
	}
	for in, want := range cases {
		if got := NormalizeIssueNumber(in); got != want {
			t.Errorf("NormalizeIssueNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

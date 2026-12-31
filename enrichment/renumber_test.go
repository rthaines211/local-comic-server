package enrichment

import (
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// Task 371 with only a key.
func TestANewNumberBringsItsOwnDetails(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "saga", "Saga", 2012, 1)
	id := "saga-001"
	fake.searchResults["Saga"] = []comicvine.Volume{sagaVolume()}
	fake.volumes[49019] = &comicvine.VolumeDetail{Volume: sagaVolume()}
	fake.issues[49019] = []comicvine.Issue{{ID: 1, Number: "1", Title: "One", Summary: "First."}, {ID: 13, Number: "13", Title: "Thirteen", Summary: "Unlucky."}}
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	check := func(what, title, summary string) {
		t.Helper()
		if e, err := st.GetIssueEnrichment(id); err != nil || e.Title != title || e.Summary != summary {
			t.Errorf("%s: %+v, %v", what, e, err)
		}
	}
	edit := func(p store.IssueMetadataPatch) {
		t.Helper()
		if err := st.UpdateIssueMetadata(id, p); err != nil {
			t.Fatal(err)
		}
		if err := w.Renumbered("saga", id); err != nil {
			t.Fatal(err)
		}
	}
	p := func(s string) *string { return &s }
	check("matched", "One", "First.")
	edit(store.IssueMetadataPatch{Number: p("13")})
	check("13", "Thirteen", "Unlucky.")

	// Not on ComicVine yet: the old details go, and the worker asks again.
	edit(store.IssueMetadataPatch{Number: p("14")})
	check("14", "", "")
	fake.issues[49019] = append(fake.issues[49019], comicvine.Issue{ID: 14, Number: "14", Title: "Fourteen"})
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	check("14, later", "Fourteen", "")

	// What was typed stays.
	edit(store.IssueMetadataPatch{Number: p("1"), Title: p("Mine")})
	check("typed", "Mine", "First.")

	// A series without a match has nothing to change.
	seed(t, st, "other", "Other", 0, 1)
	if err := w.Renumbered("other", "other-001"); err != nil {
		t.Error(err)
	}
}

// Task 359.
func TestSpellingsThatAreTheSameName(t *testing.T) {
	for _, c := range []struct{ folder, vine string }{
		{"Asterix", "Astérix"}, {"Astérix", "Asterix"}, {"2000AD", "2000 AD"}, {"2000 AD", "2000AD"},
		{"X23", "X-23"},
	} {
		d := Match(Wanted{Name: c.folder, Issues: 3}, []comicvine.Volume{vol(1, c.vine, 1977, 2300), vol(2, c.vine+" Special", 1980, 5)})
		if !d.Auto || d.Volume.ID != 1 {
			t.Errorf("%s: %+v", c.folder, d)
		}
	}
	// Joined words are the same name, but not without a year that says so too.
	spidey := []comicvine.Volume{vol(1, "Spider-Man", 2016, 21)}
	if d := Match(Wanted{Name: "Spiderman", Year: 2016, YearNamed: true, Issues: 21}, spidey); !d.Auto {
		t.Errorf("Spiderman (2016): %+v", d)
	}
	if d := Match(Wanted{Name: "Spiderman", Issues: 21}, spidey); d.Auto {
		t.Errorf("Spiderman: %+v", d)
	}
	if d := Match(Wanted{Name: "Nowhere", Year: 2013, YearNamed: true, Issues: 5},
		[]comicvine.Volume{vol(1, "Now Here", 2013, 5), vol(2, "Nowhere", 2013, 5)}); d.Auto {
		t.Errorf("Nowhere: %+v", d)
	}
}

func TestSearchAsksInTheOtherSpelling(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	seed(t, st, "ad", "2000AD", 0, 3)
	fake.searchResults["2000 AD"] = []comicvine.Volume{vol(5, "2000 AD", 1977, 2300)}
	fake.volumes[5] = &comicvine.VolumeDetail{Volume: vol(5, "2000 AD", 1977, 2300)}
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	if s, _ := st.GetEnrichmentState("ad"); s.Status != "enriched" {
		t.Errorf("%+v", s)
	}
}

package enrichment

import (
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

func editions() []comicvine.Volume {
	return []comicvine.Volume{
		{ID: 1, Name: "Saga", StartYear: 2012, Publisher: "Image", CountOfIssues: 66},
		{ID: 2, Name: "Saga", StartYear: 2013, Publisher: "Cross Cult", CountOfIssues: 11},
		{ID: 3, Name: "Saga", StartYear: 2013, Publisher: "Urban Comics", CountOfIssues: 11},
	}
}

func TestLanguageDecides(t *testing.T) {
	for _, c := range []struct {
		name  string
		w     Wanted
		list  []comicvine.Volume
		first int
		auto  bool
	}{
		{"everyone else", Wanted{Name: "Saga", Issues: 5}, editions(), 1, true},
		{"everyone else, by year", Wanted{Name: "Saga", Year: 2012, YearNamed: true, Issues: 5}, editions(), 1, true},
		{"a German reader", Wanted{Name: "Saga", Issues: 5, Language: "de"}, editions(), 2, true},
		{"a French reader", Wanted{Name: "Saga", Issues: 5, Language: "fr"}, editions(), 3, true},
		{"the German edition's year", Wanted{Name: "Saga", Year: 2013, YearNamed: true, Issues: 5, Language: "de"}, editions(), 2, true},
		{"the original's year: first, but a person is asked", Wanted{Name: "Saga", Year: 2012, YearNamed: true, Issues: 5, Language: "de"}, editions(), 2, false},
		{"more issues than the edition has", Wanted{Name: "Saga", Issues: 40, Language: "de"}, editions(), 1, false},
		{"no edition in Polish", Wanted{Name: "Saga", Issues: 5, Language: "pl"}, editions(), 1, true},
		{"only the original is known", Wanted{Name: "Saga", Year: 2012, YearNamed: true, Issues: 5, Language: "de"}, editions()[:1], 1, true},
		{"an edition of another Saga", Wanted{Name: "Saga", Year: 1990, YearNamed: true, Issues: 5, Language: "de"},
			[]comicvine.Volume{{ID: 9, Name: "Saga", StartYear: 1990, Publisher: "Marvel", CountOfIssues: 8}, editions()[1]}, 9, true},
		{"Panini Comics may be German", Wanted{Name: "Saga", Issues: 5, Language: "de"},
			[]comicvine.Volume{editions()[0], {ID: 4, Name: "Saga", StartYear: 2014, Publisher: "Panini Comics", CountOfIssues: 9}}, 1, false},
	} {
		d := Match(c.w, c.list)
		got := d.Volume.ID
		if !d.Auto && len(d.Candidates) > 0 {
			got = d.Candidates[0].ID
		}
		if d.Auto != c.auto || got != c.first {
			t.Errorf("%s: first %d, alone %v; want %d, %v", c.name, got, d.Auto, c.first, c.auto)
		}
	}
}

func TestEditionOf(t *testing.T) {
	st, _, _ := newWorkerTest(t)
	in := func(folder, publisher string, files ...string) string {
		var issues []store.Issue
		for _, f := range files {
			issues = append(issues, store.Issue{Filename: f})
		}
		return EditionOf(st, &store.Series{FolderPath: "/c/" + folder, Publisher: publisher}, issues)
	}
	if got := in("Saga (German)", ""); got != "" {
		t.Errorf("without the setting = %q", got)
	}
	st.SetReads("de")
	for _, c := range []struct{ folder, publisher, file, want string }{
		{"Saga", "", "Saga 001.cbz", "de"},
		{"Saga (French)", "", "Saga 001.cbz", "fr"},
		{"Saga", "", "Saga T01.cbz", "fr"},
		{"Saga (English)", "", "Saga 001.cbz", ""},
		{"Saga", "Image", "Saga 001.cbz", ""},
		{"Saga", "Panini Comics", "Saga 001.cbz", "de"},
		{"Saga", "ECC Ediciones", "Saga 001.cbz", "es"},
	} {
		if got := in(c.folder, c.publisher, c.file); got != c.want {
			t.Errorf("%+v = %q", c, got)
		}
	}
}

// Changing the setting has what waits in the Inbox looked up again, and an update of LCS
// for someone who never chose a language doesn't.
func TestLanguageChangeLooksAgain(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	if err := st.UpsertSeries(store.Series{ID: "saga", Name: "Saga", FolderPath: "/saga", IssueCount: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceIssues("saga", []store.Issue{{ID: "a", SeriesID: "saga", Filename: "Saga 001.cbz", Number: "1"}}); err != nil {
		t.Fatal(err)
	}
	list := append(editions(), comicvine.Volume{ID: 7, Name: "Saga", StartYear: 1985, Publisher: "Other", CountOfIssues: 50})
	fake.searchResults["Saga"] = list
	for _, v := range list {
		fake.volumes[v.ID] = &comicvine.VolumeDetail{Volume: v}
		fake.issues[v.ID] = []comicvine.Issue{{ID: 100 + v.ID, Number: "1", Title: v.Publisher}}
	}
	drain(t, w)
	if e, _ := st.GetEnrichmentState("saga"); e.Status != "pending_review" {
		t.Fatalf("status = %s", e.Status)
	}
	st.SetReads("de")
	drain(t, w)
	if got := details(t, st)["a"]; got.Title != "Cross Cult" {
		t.Errorf("issue 1 = %+v, want the German edition's", got)
	}
	if got := knownOf(Wanted{Name: "x"}); got != "4 {Name:x Year:0 Issues:0 YearNamed:false Collected:false Publisher: Singles:false Foreign:false Mixed:false}" {
		t.Errorf("knownOf = %q, not what older versions wrote", got)
	}
}

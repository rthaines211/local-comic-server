package enrichment

import (
	"fmt"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// shelve puts a folder of files in the library, numbered as a scan does.
func shelve(t *testing.T, st *store.Store, folder string, files ...string) *store.Series {
	t.Helper()
	s := store.Series{ID: "s", Name: folder, FolderPath: "/comics/" + folder, IssueCount: len(files)}
	if err := st.UpsertSeries(s); err != nil {
		t.Fatal(err)
	}
	var issues []store.Issue
	for n, f := range files {
		number, _ := parse.IssueNumber(f, parse.SeriesTitle(folder, files))
		issues = append(issues, store.Issue{ID: fmt.Sprint("s-", n), SeriesID: "s", Filename: f, Number: number, Position: n})
	}
	if err := st.ReplaceIssues("s", issues); err != nil {
		t.Fatal(err)
	}
	return &s
}

func numbered(format string, n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf(format, i+1))
	}
	return out
}

func TestOnlyASeriesOwnIssuesCount(t *testing.T) {
	nightwing := numbered("Nightwing %03d (2016).cbz", 22)
	for _, c := range []struct {
		what, folder string
		files        []string
		want         int
	}{
		{"an annual", "Nightwing (2016)", append(nightwing[:22:22], "Nightwing Annual 001 (2017).cbz"), 22},
		{"a special", "Nightwing (2016)", append(nightwing[:22:22], "Nightwing Special 001.cbz"), 22},
		{"one without a number", "Nightwing (2016)", append(nightwing[:22:22], "Nightwing Sketchbook.cbz"), 22},
		{"a collected edition", "Nightwing (2016)", append(nightwing[:22:22], "Nightwing v01.cbz"), 22},
		{"second copies", "Nightwing (2016)", append(nightwing[:22:22], "Nightwing 003.cbr", "Nightwing 4 (2016) (Digital).cbz", "005.cbz"), 22},
		{"an issue called special", "Nightwing (2016)", append(nightwing[:22:22], "Nightwing 023 - Special Delivery.cbz"), 23},
		// Two series in one folder are no copies of each other.
		{"another year", "Nightwing", append(nightwing[:22:22], "Nightwing 001 (2011).cbz"), 23},
		{"another volume", "Nightwing", append(numbered("Nightwing v4 %03d.cbz", 5), "Nightwing v3 001.cbz"), 6},
		{"another name", "Nightwing", append(nightwing[:22:22], "Robin 001.cbz"), 23},
		{"only annuals", "Nightwing Annual (2016)", numbered("Nightwing Annual %03d.cbz", 3), 3},
		{"only specials", "Nightwing Special", numbered("Nightwing Special %03d.cbz", 3), 3},
		{"only books", "Saga", numbered("Saga v%02d.cbz", 9), 9},
	} {
		st, _, _ := newWorkerTest(t)
		w, err := WantedFor(st, shelve(t, st, c.folder, c.files...))
		if err != nil || w.Issues != c.want {
			t.Errorf("%s: %d issues, %v, want %d", c.what, w.Issues, err, c.want)
		}
	}
}

func TestAnAnnualDoesNotKeepASeriesFromItsMatch(t *testing.T) {
	st, fake, w := newWorkerTest(t)
	shelve(t, st, "Nightwing (2016)", append(numbered("Nightwing %03d.cbz", 22), "Nightwing Annual 001.cbz")...)
	v := vol(1, "Nightwing", 2016, 22)
	fake.searchResults["Nightwing"] = []comicvine.Volume{v}
	fake.volumes[1] = &comicvine.VolumeDetail{Volume: v}
	fake.issues[1] = []comicvine.Issue{{ID: 5, Number: "1", Title: "Better Than Batman", CoverDate: "2016-09-01"}}
	drain(t, w)
	d, err := st.ListIssueEnrichmentForSeries("s")
	if err != nil || d["s-0"].Title != "Better Than Batman" {
		t.Errorf("issue 1: %+v, %v", d["s-0"], err)
	}
	if a, ok := d["s-22"]; ok {
		t.Errorf("the annual got %+v", a)
	}

	// What an older version gave it goes, but not what someone typed.
	title := "Mine"
	if err := st.UpdateIssueMetadata("s-22", store.IssueMetadataPatch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertIssueEnrichment(store.IssueEnrichment{IssueID: "s-22", VineID: 5, Title: "Better Than Batman", Summary: "Wrong", CoverDate: "2016-09-01"}); err != nil {
		t.Fatal(err)
	}
	if err := w.fixExtras(); err != nil {
		t.Fatal(err)
	}
	d, _ = st.ListIssueEnrichmentForSeries("s")
	if a := d["s-22"]; a.VineID != 0 || a.Title != "Mine" || a.Summary != "" || a.CoverDate != "" {
		t.Errorf("the annual kept %+v", a)
	}
	if d["s-0"].Title != "Better Than Batman" {
		t.Errorf("issue 1 lost its details: %+v", d["s-0"])
	}
}

// Annual 1 isn't issue 1, even as the only comic of the series.
func TestALoneAnnualOnlyTakesDetailsFromAnnuals(t *testing.T) {
	for volume, want := range map[string]bool{"Nightwing": false, "Nightwing Annual": true} {
		st, fake, w := newWorkerTest(t)
		shelve(t, st, "Nightwing (2016)", "Nightwing Annual 001.cbz")
		v := vol(1, volume, 2016, 22)
		fake.volumes[1] = &comicvine.VolumeDetail{Volume: v}
		fake.issues[1] = []comicvine.Issue{{ID: 5, Number: "1", Title: "One"}}
		if err := w.Pick("s", 1); err != nil {
			t.Fatal(err)
		}
		d, err := st.ListIssueEnrichmentForSeries("s")
		if _, got := d["s-0"]; err != nil || got != want {
			t.Errorf("%s: %+v, %v", volume, d, err)
		}
	}
}

func by(publisher string, v comicvine.Volume) comicvine.Volume {
	v.Publisher = publisher
	return v
}

func TestAForeignEditionIsNoRival(t *testing.T) {
	saga := []comicvine.Volume{by("Urban Comics", vol(2, "Saga", 2013, 11)), by("Image", vol(1, "Saga", 2012, 72))}
	wars := []comicvine.Volume{by("Panini Comics", vol(2, "Star Wars", 2015, 68)), by("Marvel", vol(1, "Star Wars", 2015, 75))}
	bots := []comicvine.Volume{by("Image", vol(1, "Transformers", 2023, 24)), by("Panini Verlag", vol(2, "Transformers", 2024, 6)), by("Urban Comics", vol(3, "Transformers", 2024, 5))}
	for _, c := range []struct {
		what string
		want Wanted
		vols []comicvine.Volume
		auto int
	}{
		{"three issues of Saga", Wanted{Name: "Saga", Year: 2012, YearNamed: true, Issues: 3}, saga, 1},
		{"without a year", Wanted{Name: "Saga", Issues: 3}, saga, 1},
		{"Star Wars", Wanted{Name: "Star Wars", Year: 2015, YearNamed: true, Issues: 40}, wars, 1},
		{"Transformers", Wanted{Name: "Transformers", Year: 2023, YearNamed: true, Issues: 4}, bots, 1},
		{"issue 8, whose own year is the French one's, and which says Image",
			Wanted{Name: "Saga", Year: 2013, Issues: 1, Publisher: "Image Comics"}, saga, 1},

		{"the folder has the year of the French one", Wanted{Name: "Saga", Year: 2013, YearNamed: true, Issues: 3}, saga, 0},
		{"the comics are Urban's", Wanted{Name: "Saga", Year: 2012, YearNamed: true, Issues: 3, Publisher: "Urban Comics"}, saga, 0},
		{"their names are French", Wanted{Name: "Saga", Year: 2012, YearNamed: true, Issues: 3, Foreign: true}, saga, 0},
		{"the same with only the English one to choose", Wanted{Name: "Saga", Year: 2012, YearNamed: true, Issues: 3, Foreign: true}, saga[1:], 0},
		{"the comics name another publisher", Wanted{Name: "Star Wars", Year: 2015, YearNamed: true, Issues: 40, Publisher: "Dark Horse Comics"}, wars, 0},
		{"two in English", Wanted{Name: "Star Wars", Year: 2015, YearNamed: true, Issues: 40},
			append([]comicvine.Volume{by("Titan", vol(3, "Star Wars", 2015, 60))}, wars...), 0},
	} {
		d := Match(c.want, c.vols)
		if d.Auto != (c.auto != 0) || d.Auto && d.Volume.ID != c.auto {
			t.Errorf("%s: auto %v %+v, want %d", c.what, d.Auto, d.Volume, c.auto)
		}
		if !d.Auto && len(d.Candidates) != len(c.vols) {
			t.Errorf("%s: %d to choose from", c.what, len(d.Candidates))
		}
	}
}

func TestForeignName(t *testing.T) {
	for name, want := range map[string]bool{
		"Saga (2012)": false, "Saga 001 (2012) (Digital) (Zone-Empire).cbz": false, "The French Connection": false,
		"Terminator T2 001.cbz": false, "Deadpool (2012) (GetComics.INFO).cbz": false, "Saga (Italics)": false,
		"Saga (French)": true, "Saga [FR]": true, "Saga T01 (2013).cbr": true, "Saga Tome 1.cbz": true,
		"Saga 01 (Urban Comics) (2013).cbz": true, "Star Wars 001 (Panini Verlag).cbz": true, "Saga 001 (Español).cbz": true,
		"Saga (Edition Française)": true,
	} {
		if got := metadata.ForeignName(name); got != want {
			t.Errorf("metadata.ForeignName(%q) = %v", name, got)
		}
	}
}

func TestALeadingTheIsOptional(t *testing.T) {
	spidey := []comicvine.Volume{
		vol(3, "Amazing Spider-Man Family", 2018, 9),
		vol(1, "The Amazing Spider-Man", 2018, 93), vol(2, "The Amazing Spider-Man", 2014, 20),
		by("Panini Comics", vol(4, "Amazing Spider-Man", 2018, 80)),
	}
	spidey[1].Publisher, spidey[2].Publisher = "Marvel", "Marvel"
	for _, name := range []string{"Amazing Spider Man", "The Amazing Spider-Man", "Amazing Spider-Man, The"} {
		d := Match(Wanted{Name: name, Year: 2018, YearNamed: true, Issues: 40}, spidey)
		if !d.Auto || d.Volume.ID != 1 {
			t.Errorf("%s: %+v", name, d)
		}
	}
	for _, c := range []struct {
		what string
		want Wanted
		vols []comicvine.Volume
		auto int
	}{
		{"a folder with a The that ComicVine leaves out", Wanted{Name: "The Saga", Year: 2012, Issues: 3}, []comicvine.Volume{vol(1, "Saga", 2012, 72)}, 1},
		{"both spellings the same year", Wanted{Name: "Batman", Year: 2016, YearNamed: true, Issues: 3},
			[]comicvine.Volume{vol(1, "The Batman", 2016, 12), vol(2, "Batman", 2016, 163)}, 0},
		{"another year", Wanted{Name: "Flash", Year: 2016, YearNamed: true, Issues: 3},
			[]comicvine.Volume{vol(1, "The Flash", 2011, 52)}, 0},
		{"no year", Wanted{Name: "Boys", Issues: 3}, []comicvine.Volume{vol(1, "The Boys", 2006, 72), vol(2, "Boys Over Flowers", 2003, 36)}, 0},
	} {
		d := Match(c.want, c.vols)
		if d.Auto != (c.auto != 0) || d.Auto && d.Volume.ID != c.auto {
			t.Errorf("%s: %+v", c.what, d)
		}
	}
	// The one spelled alike comes first.
	d := Match(Wanted{Name: "Batman", Year: 2016, YearNamed: true, Issues: 3}, []comicvine.Volume{vol(1, "The Batman", 2016, 12), vol(2, "Batman", 2016, 163)})
	if d.Candidates[0].ID != 2 {
		t.Errorf("first is %+v", d.Candidates[0])
	}
	if name, _, _ := lookup(&store.Series{Name: "Flash, The (2016)"}); name != "The Flash" {
		t.Errorf("asks for %q", name)
	}
}

package enrichment

import (
	"errors"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/internal/testvine"
)

// Task 417, with a key.
func TestDrStrangeIsDoctorStrange(t *testing.T) {
	st, _, _ := newWorkerTest(t)
	site := &testvine.Site{}
	want := site.Add("Doctor Strange", 2015, 1, "Marvel")
	site.AddIssues(want, 1)
	w := NewWorker(st, site.Client(t))
	hits, err := w.Search("Dr. Strange")
	if err != nil || len(hits) != 1 || hits[0].VolumeID != want {
		t.Errorf("by hand: %+v %v", hits, err)
	}
	seed(t, st, "dr", "Dr. Strange", 2015, 1)
	if _, err := w.processOne(); err != nil {
		t.Fatal(err)
	}
	if e, err := st.GetSeriesEnrichment("dr"); err != nil || e.VolumeID != want {
		t.Errorf("by itself: %+v %v", e, err)
	}
}

// Tasks 390 and 402: the count goes on after a restart, and what was asked before still
// answers with nothing left.
func TestASavedSearchAnswersWithNothingLeft(t *testing.T) {
	st, _, _ := newWorkerTest(t)
	site := &testvine.Site{}
	v := site.Add("Saga", 2012, 3, "Image")
	site.AddIssues(v, 3)
	c := site.Client(t)
	w := NewWorker(st, c)
	if hits, err := w.Search("Saga"); err != nil || len(hits) != 1 {
		t.Fatalf("%+v %v", hits, err)
	}
	for i := 0; c.Available(comicvine.Searches) > 0; i++ {
		if _, err := c.SearchVolumes("other " + string(rune('a'+i%26)) + string(rune('a'+i/26))); err != nil {
			t.Fatal(err)
		}
	}
	asked := len(site.Asked)
	if hits, err := w.Search("Saga"); err != nil || len(hits) != 1 {
		t.Errorf("asked before: %+v %v", hits, err)
	}
	if _, err := w.Search("Never Asked"); !errors.Is(err, comicvine.ErrLimit) {
		t.Errorf("not asked before: %v", err)
	}
	if len(site.Asked) != asked {
		t.Error("ComicVine was asked")
	}
}

// Task 391: texts saved on one line get their paragraphs back; typed ones stay.
func TestSavedTextsGetTheirParagraphsBack(t *testing.T) {
	st, _, _ := newWorkerTest(t)
	site := &testvine.Site{}
	v := site.Add("Saga", 2012, 1, "Image")
	site.Vols[v-1].Description = "<p>One.</p><p>Two.</p>"
	site.AddIssues(v, 1)
	site.Issues[v][0].Summary = "<p>First.</p><p>Second.</p>"
	w := NewWorker(st, site.Client(t))
	seed(t, st, "a", "Saga", 2012, 1)
	for range 5 {
		if _, err := w.processOne(); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when, description, summary string) {
		t.Helper()
		var d, s string
		if err := st.DB().QueryRow(`SELECT description, (SELECT summary FROM issue_enrichment WHERE issue_id = 'a-001') FROM series_enrichment WHERE series_id = 'a'`).Scan(&d, &s); err != nil || d != description || s != summary {
			t.Errorf("%s: %q %q %v", when, d, s, err)
		}
	}
	check("new", "One.\n\nTwo.", "First.\n\nSecond.")
	run := func(q string) {
		t.Helper()
		if _, err := st.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	run(`UPDATE series_enrichment SET description = 'One. Two.'`)
	run(`UPDATE issue_enrichment SET summary = 'First. Second.', manual_fields = '["summary"]'`)
	if err := w.fixParagraphs(); err != nil {
		t.Fatal(err)
	}
	check("fixed", "One.\n\nTwo.", "First. Second.")
	run(`UPDATE series_enrichment SET description = 'One. Two.'`)
	if err := w.fixParagraphs(); err != nil {
		t.Fatal(err)
	}
	check("only once", "One. Two.", "First. Second.")
}

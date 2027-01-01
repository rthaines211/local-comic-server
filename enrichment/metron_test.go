package enrichment

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/metron"
	"github.com/rthaines211/gutter-server/store"
)

type fakeMetron struct {
	volume int
	issues map[int]metron.Issue
	err    error
	asked  []string
}

func (f *fakeMetron) SeriesByCVID(id int) (*metron.Series, error) {
	f.asked = append(f.asked, fmt.Sprint("series ", id))
	if f.err != nil {
		return nil, f.err
	}
	if id != f.volume {
		return nil, metron.ErrNotFound
	}
	return &metron.Series{ID: 900, Name: "Saga", CVID: id}, nil
}

func (f *fakeMetron) ListSeriesIssues(int) (out []metron.IssueResult, err error) {
	for id, i := range f.issues {
		out = append(out, metron.IssueResult{ID: id, Number: i.Number, CoverDate: i.CoverDate})
	}
	return out, f.err
}

func (f *fakeMetron) GetIssue(id int) (*metron.Issue, error) {
	f.asked = append(f.asked, fmt.Sprint("issue ", id))
	i := f.issues[id]
	i.ID = id
	return &i, f.err
}

func sagaOnMetron() *fakeMetron {
	return &fakeMetron{volume: 49019, issues: map[int]metron.Issue{
		// Metron's own numbers can be those of other issues on ComicVine.
		1: {Number: "2", Title: "Two", Desc: "They flee.", CoverDate: "2012-04-11", CVID: 777,
			Credits: []metron.Credit{{Creator: "Fiona Staples", Roles: []string{"artist", "cover"}}}},
		70: {Number: "1", Title: "Metron's One", Desc: "M", CoverDate: "1999-01-01"},
	}}
}

func TestMetronFillsWhatComicVineLacks(t *testing.T) {
	st, _, w := matchedSaga(t)
	fake := sagaOnMetron()
	w.Metron = fake
	land(t, st, issue("saga-002", "2"), issue("saga-003", "3"))
	drain(t, w)

	got := details(t, st)
	two := got["saga-002"]
	if two.Title != "Two" || two.Summary != "They flee." || two.CoverDate != "2012-04-11" || two.VineID != 777 ||
		!strings.Contains(two.Creators, `"artist, cover"`) {
		t.Errorf("issue 2 = %+v", two)
	}
	if one := got["saga-001"]; one.Title != "One" || one.CoverDate != "2012-03-14" {
		t.Errorf("issue 1 had details, now %+v", one)
	}
	if _, ok := got["saga-003"]; ok {
		t.Error("issue 3 is on neither")
	}

	asked := len(fake.asked)
	drain(t, w)
	if len(fake.asked) != asked {
		t.Errorf("asked again: %v", fake.asked[asked:])
	}
}

// What ComicVine says later wins, and what it leaves blank stays Metron's.
func TestComicVineComesAfterMetron(t *testing.T) {
	st, vine, w := matchedSaga(t)
	fake := sagaOnMetron()
	two := fake.issues[1]
	two.CVID = 0
	fake.issues[1] = two
	w.Metron = fake
	land(t, st, issue("saga-002", "2"))
	drain(t, w)
	vine.issues[49019] = append(vine.issues[49019], comicvine.Issue{ID: 2, Number: "2", CoverDate: "2012-04-18"})
	if _, err := st.DB().Exec(`UPDATE enrichment_state SET refresh_at = 1`); err != nil {
		t.Fatal(err)
	}
	drain(t, w)
	if got := details(t, st)["saga-002"]; got.VineID != 2 || got.Title != "Two" || got.CoverDate != "2012-04-18" {
		t.Errorf("issue 2 = %+v", got)
	}
}

func TestMetronLeavesAlone(t *testing.T) {
	for name, change := range map[string]func(*store.Store, *Worker){
		"a data file's library": func(_ *store.Store, w *Worker) { w.FromFile = func() bool { return true } },
		"a comic that says it's another": func(st *store.Store, _ *Worker) {
			if _, err := st.DB().Exec(`INSERT INTO issue_file_dates (issue_id, vine_issue) VALUES ('saga-002', 12345)`); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			st, _, w := matchedSaga(t)
			w.Metron = sagaOnMetron()
			land(t, st, issue("saga-002", "2"))
			change(st, w)
			drain(t, w)
			if got := details(t, st)["saga-002"]; got.Title != "" {
				t.Errorf("issue 2 = %+v", got)
			}
		})
	}
}

func TestMetronAwayIsLeftAlone(t *testing.T) {
	st, _, w := matchedSaga(t)
	fake := sagaOnMetron()
	fake.err = metron.ErrDown
	w.Metron = fake
	land(t, st, issue("saga-002", "2"))
	drain(t, w)
	drain(t, w)
	if len(fake.asked) != 1 {
		t.Errorf("asked %v, want once", fake.asked)
	}
	fake.err = nil
	w.gaps.notUntil = time.Time{}
	drain(t, w)
	if got := details(t, st)["saga-002"]; got.Title != "Two" {
		t.Errorf("once it's back: %+v", got)
	}
}

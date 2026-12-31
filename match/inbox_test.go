package match

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// Task 342: a few comics that the matching data doesn't have yet don't make a
// series no match. Too few in it still do.
func TestAFewIssuesMoreThanTheData(t *testing.T) {
	for inData, want := range map[int]string{25: store.MatchStateHighConfidence, 3: store.MatchStateNoMatch} {
		st, _ := store.NewStore(t.TempDir() + "/app.db")
		defer st.Close()
		var issues []cvIssue
		for i := range inData {
			issues = append(issues, cvIssue{id: int64(700 + i), volumeID: 70, number: fmt.Sprint(i + 1)})
		}
		cv := newCVFixtureVolumes(t, "unused", []cvVolume{{id: 70, name: "Night Courier", year: "2019", count: inData}}, issues)
		files := map[string]string{}
		for i := range 28 {
			files[fmt.Sprintf("Night Courier %03d.cbz", i+1)] = fmt.Sprint(i + 1)
		}
		lib := mkSeries(t, st, "nc", "Night Courier (2019)", files)
		if m := runAndGet(t, st, cv, lib, "nc"); m.State != want {
			t.Errorf("%d of 28: %+v", inData, m)
		}
	}
}

// Task 336.
func TestAndIsOneWordInTheMatchingData(t *testing.T) {
	names := []string{"Day & Night", "Day + Night", "Day and Night"}
	for _, folder := range names {
		for _, theirs := range names {
			st, _ := store.NewStore(t.TempDir() + "/app.db")
			defer st.Close()
			cv := newCVFixtureVolumes(t, "unused", []cvVolume{{id: 70, name: theirs, year: "2019", count: 1}}, []cvIssue{{id: 700, volumeID: 70, number: "1"}})
			lib := mkSeries(t, st, "dn", folder+" (2019)", map[string]string{folder + " 001.cbz": "1"})
			if m := runAndGet(t, st, cv, lib, "dn"); m.State != store.MatchStateHighConfidence || m.VolumeID != "70" {
				t.Errorf("%s and %s: %+v", folder, theirs, m)
			}
			hits, err := NewRunner(st, cv, nil, nil).SearchVolumes(folder, 5, nil)
			if err != nil || len(hits) != 1 {
				t.Errorf("search %s for %s: %v %v", folder, theirs, hits, err)
			}
		}
	}
}

// Task 341: a run gives new issues of a confirmed series their titles, also those
// that an earlier run tied and left without.
func TestRunFillsTitlesOfConfirmedSeries(t *testing.T) {
	st, _ := store.NewStore(t.TempDir() + "/app.db")
	defer st.Close()
	lib := t.TempDir()
	writeCBZ(t, lib+"/Saga (2012)/Saga 001 (2012).cbz", []byte("a"))
	writeCBZ(t, lib+"/Saga (2012)/Saga 002 (2012).cbz", []byte("b"))
	mustSeries(t, st, "saga", "Saga (2012)", lib+"/Saga (2012)", map[string]string{"Saga 001 (2012).cbz": "1", "Saga 002 (2012).cbz": "2"})
	confirmSeries(t, st, "saga", store.SourceComicVine, "49019")
	r := NewRunner(st, newCVFixture(t, "unused"), []string{lib}, func() int64 { return 1 })
	if fr, err := r.FillConfirmed(context.Background(), mustGetSeries(t, st, "saga")); err != nil || len(fr.Bound) == 0 {
		t.Fatal(fr, err) // tied, without details, as before
	}
	res, err := r.Run(context.Background())
	if err != nil || len(res.Filled) == 0 {
		t.Fatalf("%+v %v", res, err)
	}
	got, _ := st.ListIssueEnrichmentForSeries("saga")
	titles := 0
	for _, e := range got {
		if e.Title != "" {
			titles++
		}
	}
	if titles == 0 {
		t.Errorf("no titles: %+v", got)
	}
	if res, err := r.Run(context.Background()); err != nil || len(res.Filled) != 0 {
		t.Errorf("the second run filled %v again, %v", res.Filled, err)
	}
	if m, _ := st.GetSeriesMatch("saga"); m.State != store.MatchStateConfirmed {
		t.Errorf("%+v", m)
	}
}

// A run doesn't write its guess over what a person decides meanwhile, and doesn't
// keep them waiting for a series it is at.
func TestAPersonDecidesDuringARun(t *testing.T) {
	r := &Runner{}
	at, tries := make(chan bool, 1), 0
	picked := false
	go func() {
		<-at
		done := r.Decide()
		picked = true
		done()
	}()
	err := r.Alone(context.Background(), func(ctx context.Context) error {
		if tries++; tries > 1 {
			if !picked {
				t.Error("went on before the person had decided")
			}
			return nil
		}
		at <- true
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
			t.Error("the person has to wait")
			return nil
		}
	})
	if err != nil || tries != 2 {
		t.Errorf("%d tries, %v", tries, err)
	}
}

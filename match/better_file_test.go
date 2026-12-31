package match

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/store"
)

func newFileStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.NewStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// Task 389.
func TestVolThreeIssueTwelveIsIssueTwelve(t *testing.T) {
	st := newFileStore(t)
	const file = "Batman Vol. 3 Issue 12.cbz"
	lib := mkSeries(t, st, "b", "Batman (2016)", map[string]string{file: ""})
	cv := newCVFixtureVolumes(t, "unused",
		[]cvVolume{{id: 91273, name: "Batman", year: "2016", count: 160}, {id: 91274, name: "Batman, Vol. 3", year: "2017", count: 1}},
		[]cvIssue{{id: 3, volumeID: 91273, number: "3"}, {id: 12, volumeID: 91273, number: "12"}, {id: 13, volumeID: 91274, number: "1"}})
	if m := runAndGet(t, st, cv, lib, "b"); m.VolumeID != "91273" {
		t.Fatalf("series: %+v", m)
	}
	ims, err := st.ListIssueMatchesForSeries("b")
	if err != nil || len(ims) != 1 || ims[0].UpstreamID != "12" {
		t.Errorf("tied to %+v, %v", ims, err)
	}
	if is, _ := st.ListIssues("b"); is[0].Format != "single" {
		t.Errorf("listed as %q", is[0].Format)
	}
}

// Task 396.
func TestATypedNameIsMatched(t *testing.T) {
	saga2 := []cvVolume{{id: 60002, name: "Saga", year: "1985", count: 3}}
	for folder, typed := range map[string]store.SeriesMetadataPatch{
		"stuff":           {Name: ptr("Saga (2012)")},
		"From Dad's disk": {Name: ptr("Saga"), Year: ptr(2012)},
		"scans (2012)":    {Name: ptr("Saga")},
		"Saga":            {Year: ptr(2012)},
	} {
		st := newFileStore(t)
		lib := mkSeries(t, st, "s", folder, map[string]string{"001.cbz": "1", "002.cbz": "2"})
		cv := newCVFixtureVolumes(t, "unused", saga2, []cvIssue{{id: 71, volumeID: 60002, number: "1"}, {id: 72, volumeID: 60002, number: "2"}})
		if m := runAndGet(t, st, cv, lib, "s"); m.VolumeID != "" {
			t.Fatalf("%s before: %+v", folder, m)
		}
		if err := st.UpdateSeriesMetadata("s", typed); err != nil {
			t.Fatal(err)
		}
		if m := runAndGet(t, st, cv, lib, "s"); m.VolumeID != "49019" || m.State != store.MatchStateHighConfidence {
			t.Errorf("%s: %+v", folder, m)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// Task 397.
func TestAYearBesideTheFoldersIsAQuestion(t *testing.T) {
	st := newFileStore(t)
	lib := mkSeries(t, st, "x", "X-Men (2022)", map[string]string{"X-Men 001.cbz": "1", "X-Men 002.cbz": "2"})
	cv := newCVFixtureVolumes(t, "unused", []cvVolume{{id: 138017, name: "X-Men", year: "2021", count: 35}},
		[]cvIssue{{id: 1, volumeID: 138017, number: "1"}, {id: 2, volumeID: 138017, number: "2"}})
	m := runAndGet(t, st, cv, lib, "x")
	if m.VolumeID != "138017" || m.State != store.MatchStateAmbiguous || m.Penalties != `{"year":"local 2022 vs volume start 2021"}` {
		t.Fatalf("%+v", m)
	}
	r := NewRunner(st, cv, []string{lib}, func() int64 { return 1 })
	if err := r.Reverify("x"); err != nil {
		t.Fatal(err)
	}
	if m, _ := st.GetSeriesMatch("x"); m.State != store.MatchStateAmbiguous {
		t.Errorf("looked at again: %+v", m)
	}
	// A person says it is that one.
	if err := r.Rematch(context.Background(), "x", store.SourceComicVine, "138017"); err != nil {
		t.Fatal(err)
	}
	if m, _ := st.GetSeriesMatch("x"); m.State != store.MatchStateHighConfidence {
		t.Errorf("picked: %+v", m)
	}
}

// Tasks 414 and 417.
func TestNamesThatAreTheSame(t *testing.T) {
	for _, c := range []struct{ folder, volume string }{
		{"Dr. Strange (2015)", "Doctor Strange"}, {"Doctor Strange (2015)", "Dr. Strange"}, {"Dr Strange (2015)", "Doctor Strange"},
		{"Mr. Miracle (2017)", "Mister Miracle"}, {"Heroes Vol. X (2017)", "Heroes Volume X"},
		{"Born i Kobenhavn (2015)", "Børn i København"}, {"Zizek (2015)", "Žižek"}, {"Zolty Waz (2015)", "Żółty Wąż"},
	} {
		st := newFileStore(t)
		lib := mkSeries(t, st, "s", c.folder, map[string]string{"001.cbz": "1"})
		year := c.folder[len(c.folder)-5 : len(c.folder)-1]
		cv := newCVFixtureVolumes(t, "unused", []cvVolume{{id: 7, name: c.volume, year: year, count: 9}}, []cvIssue{{id: 1, volumeID: 7, number: "1"}})
		if m := runAndGet(t, st, cv, lib, "s"); m.VolumeID != "7" || m.State != store.MatchStateHighConfidence {
			t.Errorf("%s: %+v", c.folder, m)
		}
		r := NewRunner(st, cv, nil, nil)
		if hits, err := r.SearchVolumes(c.folder[:len(c.folder)-7], 5, nil); err != nil || len(hits) != 1 {
			t.Errorf("search %s: %+v, %v", c.folder, hits, err)
		}
	}
	// A search goes on finding what only begins alike.
	cv := newCVFixtureVolumes(t, "unused", []cvVolume{{id: 7, name: "Mulholland Dr.", year: "2001"}}, nil)
	if hits, _ := NewRunner(newFileStore(t), cv, nil, nil).SearchVolumes("mulholland dr", 5, nil); len(hits) != 1 {
		t.Errorf("%+v", hits)
	}
}

// Task 415.
func TestAYearOrAPublisherInASearch(t *testing.T) {
	cv := newCVFixtureVolumes(t, "unused", []cvVolume{
		{id: 1, name: "Saga", year: "1985"}, {id: 2, name: "Saga", year: "2013"}, {id: 3, name: "Saga of 2012", year: "1999"},
		{id: 4, name: "Clone Saga", year: "2012"}}, nil)
	r := NewRunner(newFileStore(t), cv, nil, nil)
	for q, want := range map[string][]int64{
		"Saga 2012":                {2, 3, 4, 49019, 70001},
		"saga (2012)":              {2, 3, 4, 49019, 70001},
		"Minority Dark Horse":      {60001},
		"dark horse minority 1999": {60001},
		"Saga Dark Horse":          nil,
		"Dark Horse":               nil, // a publisher alone would be all it ever made
		"2012":                     {3},
		"Saga 1970":                nil,
	} {
		hits, err := r.SearchVolumes(q, 20, nil)
		var got []int64
		for _, h := range hits {
			got = append(got, h.VolumeID)
		}
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v (%v)", q, got, want, err)
		}
	}
	if m, ok := Meant("Saga 2012", localcv.Volume{Name: "Saga", StartYear: "2012"}); !ok || m != (Meaning{Name: "Saga", Year: 2012}) {
		t.Errorf("%+v %v", m, ok)
	}
}

// Task 420.
func TestAnUnchangedFileIsOpenedOnce(t *testing.T) {
	st := newFileStore(t)
	lib := mkSeries(t, st, "s", "Nobody Knows (2001)", map[string]string{"Nobody 001.cbz": "1", "Nobody 002.cbz": "2"})
	cv := newCVFixture(t, md5hex([]byte("a new page")))
	runAndGet(t, st, cv, lib, "s")
	// Not comics any more, with the same size and time: opening one would say so.
	for _, f := range []string{"Nobody 001.cbz", "Nobody 002.cbz"} {
		path := filepath.Join(lib, "Nobody Knows (2001)", f)
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, fi.Size()), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
			t.Fatal(err)
		}
		r := NewRunner(st, cv, []string{lib}, nil)
		if sum, err := r.firstPage("s-"+f, path); err != nil || sum != md5hex([]byte(f)) {
			t.Errorf("%s was opened again: %q %v", f, sum, err)
		}
	}
	// A file that changed is read anew.
	path := filepath.Join(lib, "Nobody Knows (2001)", "Nobody 001.cbz")
	writeCBZ(t, path, []byte("a new page"))
	if err := os.Chtimes(path, time.Now(), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	runAndGet(t, st, cv, lib, "s")
	ims, err := st.ListIssueMatchesForSeries("s")
	if err != nil || !slices.ContainsFunc(ims, func(m store.IssueMatch) bool { return m.Method == MethodFirstPageMD5 }) {
		t.Errorf("%+v, %v", ims, err)
	}
}

package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// Tasks 78 to 82, in the list.
func TestOtherNamingStylesAfterScanning(t *testing.T) {
	root := t.TempDir()
	addComics(t, root,
		"wolverine_002.cbz", "Wolverine.003.cbz", // loose: one series
		"Saga/Saga.001.2012.Digital.cbz", "Saga/Saga.002.2012.Digital.cbz",
		"Batman/Batman 025 2017.cbz", "Batman/Batman 24 2017-06-07.cbz",
		"Naruto/Naruto v01 c002.cbz", "Naruto/Naruto_v01_c003.cbz",
		"Asterix/Asterix 01 Asterix the Gaul.cbz", "Asterix/Asterix - T02 - La Serpe d'or.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	for id, want := range map[string]string{
		"wolverine": "wolverine_002.cbz=2, Wolverine.003.cbz=3",
		"saga":      "Saga.001.2012.Digital.cbz=1, Saga.002.2012.Digital.cbz=2",
		"batman":    "Batman 24 2017-06-07.cbz=24, Batman 025 2017.cbz=25",
		"naruto":    "Naruto v01 c002.cbz=2, Naruto_v01_c003.cbz=3",
		"asterix":   "Asterix 01 Asterix the Gaul.cbz=1, Asterix - T02 - La Serpe d'or.cbz=2",
	} {
		if got := numbersOf(t, srv, id); got != want {
			t.Errorf("%s: %s", id, got)
		}
	}
}

// A loose comic stays in the series it was put in when names were read worse.
func TestLooseComicStaysInItsSeries(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Batman 25 2017.cbz")
	srv := newTestServer(t)
	store.SetLibraryRoots([]string{root})
	t.Cleanup(func() { store.SetLibraryRoots(nil) })
	id := "batman-25"
	if err := srv.Store.UpsertSeries(store.Series{ID: id, Name: "Batman 25", FolderPath: store.LooseFolder(root, "Batman 25"), IssueCount: 1}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.ReplaceIssues(id, []store.Issue{{ID: store.PathToID("Batman 25 2017.cbz"), Filename: "Batman 25 2017.cbz", Number: "2017"}}); err != nil {
		t.Fatal(err)
	}
	fillRows(t, srv.Store)
	want := dumpRows(t, srv.Store)
	mustScan(t, srv, root)
	if s, err := srv.Store.GetSeries(id); err != nil || s.Name != "Batman 25" {
		t.Fatalf("%+v, %v", s, err)
	}
	for _, table := range []string{"series_match", "series_enrichment", "reading_progress", "bookmarks", "queue_series", "collection_series"} {
		if !strings.Contains(dumpRows(t, srv.Store), table+":") || !strings.Contains(want, table+":") {
			t.Errorf("%s is gone", table)
		}
	}
	addComics(t, root, "Batman 26 2017.cbz", "Batman 27 2017.cbz")
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "batman: Batman 26 2017.cbz, Batman 27 2017.cbz", "batman-25: Batman 25 2017.cbz")
}

// Task 83.
func TestPlainFoldersAreNamedAfterTheOneAbove(t *testing.T) {
	root := t.TempDir()
	addComics(t, root,
		"Batman/TPB/The Court of Owls.cbz", "Batman/TPB/Batman 02 - The City of Owls.cbz",
		"Batman/Issues/Batman 001.cbz",
		"Superman/2016/Superman 001.cbz", "Superman/2018/Superman 001.cbz",
		"Saga/Digital/001.cbz", "Saga/Omnibus/Saga.cbz",
		"Flash (2016)/HC/Flash.cbz",
		"DC/Digital/Aquaman 001.cbz",                           // a publisher's folder
		"Marvel/1985/1985 001.cbz", "Marvel/1985/1985 002.cbz", // that is its title
		"TPB/Watchmen.cbz", // nothing above it
	)
	srv := newTestServer(t)
	mustScan(t, srv, root)
	want := strings.Join([]string{
		"batman--tpb: Batman (TPB) 0", "batman: Batman 0", "dc--digital: DC 0", "flash-2016--hc: Flash (2016) (HC) 2016",
		"marvel--1985: 1985 0", "saga--omnibus: Saga (Omnibus) 0", "saga: Saga 0",
		"superman--2016: Superman (2016) 2016", "superman--2018: Superman (2018) 2018", "tpb: TPB 0"}, "\n")
	if got := namesAndYears(t, srv); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	issues, err := srv.Store.ListIssues("batman--tpb")
	if err != nil || len(issues) != 2 || issues[0].Format != "tpb" || issues[1].Format != "tpb" {
		t.Errorf("collected editions: %+v, %v", issues, err)
	}
	if issues, _ := srv.Store.ListIssues("batman"); len(issues) != 1 || issues[0].Format != "" {
		t.Errorf("single issues: %+v", issues)
	}
	before := dumpRows(t, srv.Store)
	mustScan(t, srv, root)
	wantDump(t, srv.Store, before)
}

// A library listed with "TPB" and "2016" for names gets better ones, and loses
// nothing. A typed name stays.
func TestPlainFoldersInAnExistingLibrary(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root, "Batman/TPB/Batman v01.cbz", "Superman/2016/Superman 001.cbz", "Saga/TPB/Saga v01.cbz")
	asBefore(t, srv, root, "Batman/TPB", "Superman/2016", "Saga/TPB")
	fillRows(t, srv.Store)
	mustExec(t, srv.Store, `UPDATE series SET name = 'My Saga' WHERE id = 'saga--tpb'`)
	before := dumpRows(t, srv.Store)
	for range 2 {
		scan(t, srv, root)
	}
	want := "batman--tpb: Batman (TPB) 1999\nsaga--tpb: My Saga 1999\nsuperman--2016: Superman (2016) 1999"
	if got := namesAndYears(t, srv); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	wantSame(t, srv, before, "series_match", "series_enrichment", "issue_match", "issue_enrichment", "reading_progress", "bookmarks", "queue_series", "collection_series", "reading_sessions")
}

// wantSame compares some tables with a dump made before.
func wantSame(t *testing.T, srv *Server, before string, tables ...string) {
	t.Helper()
	of := func(dump string) (out []string) {
		for _, l := range strings.Split(dump, "\n") {
			if table, _, _ := strings.Cut(l, ":"); slices.Contains(tables, table) {
				out = append(out, l)
			}
		}
		return out
	}
	got, want := of(dumpRows(t, srv.Store)), of(before)
	for _, l := range want {
		if !slices.Contains(got, l) {
			t.Errorf("lost: %s", l)
		}
	}
	for _, l := range got {
		if !slices.Contains(want, l) {
			t.Errorf("extra: %s", l)
		}
	}
}

// Task 84.
func TestMoreVolumeFoldersJoin(t *testing.T) {
	root := t.TempDir()
	addComics(t, root,
		"Blacksad/Band 1/a.cbz", "Blacksad/Band 2/b.cbz",
		"Mortadelo/Tomo 1/a.cbz", "Mortadelo/Mortadelo Tomo 2/b.cbz",
		"Dylan Dog/Volume 1/a.cbz", "Dylan Dog/Libro 2/b.cbz",
		"Bone/Book 3/c.cbz", "Bone/Book 1 - Out from Boneville/a.cbz",
		"Lanfeust/T01/a.cbz", "Lanfeust/T02 - Thanos/b.cbz",
		"Naruto/Chapter 10/x.cbz", "Naruto/Chapter 5/y.cbz", "Naruto/Volume 1/Naruto c001.cbz",
		"Terminator/T2/a.cbz", "Books/Book of Magic/a.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store,
		"blacksad: a.cbz, b.cbz", "mortadelo: a.cbz, b.cbz", "dylan-dog: a.cbz, b.cbz", "bone: a.cbz, c.cbz", "lanfeust: a.cbz, b.cbz",
		"naruto: Naruto c001.cbz, y.cbz, x.cbz", "terminator--t2: a.cbz", "books--book-of-magic: a.cbz")
	if got := numbersOf(t, srv, "naruto"); got != "Naruto c001.cbz=1, y.cbz=5, x.cbz=10" {
		t.Error(got)
	}
}

func TestMoreVolumeFoldersInAnExistingLibrary(t *testing.T) {
	srv := joinServer(t)
	st := srv.Store
	root := t.TempDir()
	addComics(t, root, "Bone/Book 1/Bone 001.cbz", "Bone/Book 2/Bone 002.cbz", "Bone/Book 3/Bone 003.cbz",
		"Saga/Digital/Volume 1/Saga 001.cbz", "Saga/Digital/Saga 002.cbz",
		"Thor/Digital/Volume 1/Thor 001.cbz")
	asBefore(t, srv, root, "Bone/Book 1", "Bone/Book 2", "Bone/Book 3")
	// "Digital" was a series with a volume in it.
	for _, name := range []string{"Saga", "Thor"} {
		id := store.SlugifyName(name) + "--digital"
		if err := st.UpsertSeries(store.Series{ID: id, Name: "Digital", FolderPath: root + "/" + name + "/Digital", IssueCount: 1}); err != nil {
			t.Fatal(err)
		}
		issues := []store.Issue{{ID: store.PathToID(name + "/Digital/Volume 1/" + name + " 001.cbz"), Filename: name + " 001.cbz", Number: "1"}}
		if name == "Saga" {
			issues = append(issues, store.Issue{ID: store.PathToID("Saga/Digital/Saga 002.cbz"), Filename: "Saga 002.cbz", Number: "2"})
		}
		if err := st.ReplaceIssues(id, issues); err != nil {
			t.Fatal(err)
		}
	}
	addUserRows(t, st)
	mustExec(t, st,
		`UPDATE series SET name = 'My Bone 3' WHERE id = 'bone--book-3'`,
		`INSERT INTO series_match(series_id, source, volume_id, state) VALUES('bone--book-2', 'comicvine', '99', 'confirmed'), ('saga--digital', 'comicvine', '7', 'confirmed')`,
		`INSERT INTO collections(id, name) VALUES(1, 'C')`,
		`INSERT INTO collection_series(collection_id, series_id) VALUES(1, 'bone--book-1'), (1, 'thor--digital')`)
	for range 2 {
		scan(t, srv, root)
		wantSeries(t, st, "bone", "bone--book-3", "saga--digital", "thor")
		wantRows(t, st, "bone", 2)
		wantRows(t, st, "bone--book-3", 1)
		wantRows(t, st, "saga--digital", 2)
		wantRows(t, st, "thor", 1)
		for q, want := range map[string]int{
			`SELECT COUNT(*) FROM series_match WHERE series_id = 'bone' AND volume_id = '99'`:                    1,
			`SELECT COUNT(*) FROM series_match WHERE series_id = 'saga--digital' AND volume_id = '7'`:            1,
			`SELECT COUNT(*) FROM collection_series WHERE series_id IN ('bone', 'thor')`:                         2,
			`SELECT COUNT(*) FROM series WHERE (id = 'bone' AND name = 'Bone') OR name IN ('My Bone 3', 'Thor')`: 3,
		} {
			if got := queryInt(t, st, q); got != want {
				t.Errorf("%s = %d, want %d", q, got, want)
			}
		}
	}
}

// Folders of one issue each that an earlier version joined as "One Chapter" stay
// that series, though the last word is read as a chapter now.
func TestJoinedIssueFoldersStayTheirSeries(t *testing.T) {
	srv := joinServer(t)
	st := srv.Store
	root := t.TempDir()
	addComics(t, root, "One/One Chapter 3/x.cbz", "One/One Chapter 4/x.cbz", "One/One Chapter 5/x.cbz")
	if err := st.UpsertSeries(store.Series{ID: "one--one-chapter", Name: "My One", FolderPath: store.LooseFolder(root+"/One", "One Chapter"), IssueCount: 3}); err != nil {
		t.Fatal(err)
	}
	var issues []store.Issue
	for _, n := range []string{"3", "4", "5"} {
		issues = append(issues, store.Issue{ID: store.PathToID("One/One Chapter " + n + "/x.cbz"), Filename: "x.cbz", Number: n})
	}
	if err := st.ReplaceIssues("one--one-chapter", issues); err != nil {
		t.Fatal(err)
	}
	addUserRows(t, st)
	for range 2 {
		scan(t, srv, root)
		wantSeries(t, st, "one--one-chapter")
		wantRows(t, st, "one--one-chapter", 3)
		if s, err := st.GetSeries("one--one-chapter"); err != nil || s.Name != "My One" {
			t.Errorf("series %+v, %v", s, err)
		}
	}
}

// A series.json names the series, whatever its folder is called.
func TestPlainFolderWithSeriesJSON(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Batman/TPB/Batman 01.cbz", "Batman/2016/Batman 001.cbz")
	if err := os.WriteFile(filepath.Join(root, "Batman/TPB/series.json"), []byte(`{"metadata": {"type": "comicSeries", "name": "Batman: Year One", "year": 1987}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t)
	typed := "2016"
	for i := range 3 {
		mustScan(t, srv, root)
		for id, want := range map[string]string{"batman--tpb": "Batman: Year One (1987)", "batman--2016": []string{"Batman (2016)", typed, typed}[i]} {
			if s, err := srv.Store.GetSeries(id); err != nil || s.Name != want {
				t.Errorf("scan %d: %s is %+v, want %q (%v)", i, id, s, want, err)
			}
		}
		if err := srv.Store.UpdateSeriesMetadata("batman--2016", store.SeriesMetadataPatch{Name: &typed}); err != nil {
			t.Fatal(err)
		}
	}
}

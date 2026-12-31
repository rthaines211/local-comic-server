package server

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func numbersOf(t *testing.T, srv *Server, id string) string {
	t.Helper()
	var out []string
	for _, i := range detail(t, srv, id).Issues {
		out = append(out, i.Name+"="+i.Number)
	}
	return strings.Join(out, ", ")
}

// asOldServer makes the library what the server before these changes would
// have made of the folder: one series, in file name order.
func asOldServer(t *testing.T, srv *Server, root, folder string) string {
	t.Helper()
	comics, err := listComics(filepath.Join(root, folder))
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(comics, func(a, b string) int {
		if naturalLess(a, b) {
			return -1
		}
		return 1
	})
	id := store.FolderSeriesID(folder)
	if err := srv.Store.UpsertSeries(store.Series{ID: id, Name: filepath.Base(folder), FolderPath: filepath.Join(root, folder), IssueCount: len(comics), CoverPath: folder + "/" + comics[0]}); err != nil {
		t.Fatal(err)
	}
	var issues []store.Issue
	for i, c := range comics {
		issues = append(issues, store.Issue{ID: store.PathToID(folder + "/" + c), Filename: c, Position: i, Number: nameNumber(c)})
	}
	if err := srv.Store.ReplaceIssues(id, issues); err != nil {
		t.Fatal(err)
	}
	return id
}

// Tasks 29 and 39.
func TestIssuesAreListedByNumber(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Absolute Batman (2024)/Absolute Batman 001.cbz", "Absolute Batman (2024)/Absolute Batman 010.cbz",
		"Absolute Batman (2024)/Absolute Batman #11.cbz", "Absolute Batman (2024)/Absolute Batman 012.cbz", "Absolute Batman (2024)/AbsBat-15.cbz",
		"Absolute Batman (2024)/Absolute Batman 016.cbz",
		"100 Bullets/100 Bullets 001.cbz", "100 Bullets/100 Bullets 002.cbz", "52/52 001.cbz", "52/52 052.cbz", "300/300.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	for range 2 {
		for id, want := range map[string]string{
			"absolute-batman-2024": "Absolute Batman 001.cbz=1, Absolute Batman 010.cbz=10, Absolute Batman #11.cbz=11, Absolute Batman 012.cbz=12, AbsBat-15.cbz=15, Absolute Batman 016.cbz=16",
			"100-bullets":          "100 Bullets 001.cbz=1, 100 Bullets 002.cbz=2",
			"52":                   "52 001.cbz=1, 52 052.cbz=52",
			"300":                  "300.cbz=",
		} {
			if got := numbersOf(t, srv, id); got != want {
				t.Errorf("%s: %s", id, got)
			}
		}
		mustScan(t, srv, root)
	}
	if s, _ := srv.Store.GetSeries("absolute-batman-2024"); filepath.Base(s.CoverPath) != "Absolute Batman 001.cbz" {
		t.Errorf("cover %s", s.CoverPath)
	}
	// A number typed in moves the comic at once, and a scan leaves it there.
	id := store.PathToID("Absolute Batman (2024)/AbsBat-15.cbz")
	if code := call(t, srv, "PATCH", "/comics/"+id+"/metadata", `{"number":"3"}`, nil); code != http.StatusOK && code != http.StatusNoContent {
		t.Fatalf("typing a number: %d", code)
	}
	for range 2 {
		if got := numbersOf(t, srv, "absolute-batman-2024"); !strings.HasPrefix(got, "Absolute Batman 001.cbz=1, AbsBat-15.cbz=3, ") {
			t.Errorf("typed number: %s", got)
		}
		mustScan(t, srv, root)
	}
}

// Task 32.
func TestMixedFolderIsSplit(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Downloads/Batman 001.cbz", "Downloads/Batman 002 (2016).cbz", "Downloads/Saga #1.cbz", "Downloads/Watchmen.cbz",
		"Downloads/007.cbz", "Saga/Saga 050.cbz")
	tagged(t, root, "Downloads/bm-003.cbz", "<Series>Batman</Series><Number>3</Number>")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	want := []string{"downloads--batman: Batman 001.cbz, Batman 002 (2016).cbz, bm-003.cbz", "downloads--saga: Saga #1.cbz",
		"downloads--watchmen: Watchmen.cbz", "downloads: 007.cbz", "saga: Saga 050.cbz"}
	wantLibrary(t, srv.Store, want...)
	wantReadable(t, srv)
	addUserRows(t, srv.Store)
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, want...)
	if body := get(srv.NewRouter(), "/library").Body.String(); strings.Contains(body, ".loose") {
		t.Errorf("/library: %s", body)
	}

	// It stays split with one title left, and new comics find their series.
	for _, f := range []string{"Saga #1.cbz", "Watchmen.cbz", "007.cbz"} {
		os.Remove(filepath.Join(root, "Downloads", f))
	}
	addComics(t, root, "Downloads/Batman 004.cbz")
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "downloads--batman: Batman 001.cbz, Batman 002 (2016).cbz, bm-003.cbz, Batman 004.cbz", "saga: Saga 050.cbz")
	addUserRows(t, srv.Store)
	wantRows(t, srv.Store, "downloads--batman", 4)

	// The folder is renamed: everything follows.
	addComic(t, root, "Downloads/Saga 002.cbz", "x")
	mustScan(t, srv, root)
	addUserRows(t, srv.Store)
	move(t, root, "Downloads", "New")
	mustScan(t, srv, root)
	wantRows(t, srv.Store, "new--batman", 4)
	wantRows(t, srv.Store, "new--saga", 1)
	wantReadable(t, srv)
	// In capitals only.
	move(t, root, "New", "NEW")
	mustScan(t, srv, root)
	wantRows(t, srv.Store, "new--batman", 4)
	wantReadable(t, srv)
}

func TestFoldersThatStayWhole(t *testing.T) {
	for name, files := range map[string][]string{
		"named after a series in it": {"Civil War/Civil War 01.cbz", "Civil War/Avengers 25.cbz", "Civil War/Thor 3.cbz"},
		"a spin-off in it":           {"Batman/Batman Eternal 001.cbz", "Batman/Detective Comics 27.cbz"},
		"a year in its name":         {"Batman (2016)/Batman 001.cbz", "Batman (2016)/Grayson 1.cbz"},
		"a reading order":            {"Crossover/01 - Avengers 25.cbz", "Crossover/02 - Thor 3.cbz", "Crossover/03 - Avengers 26.cbz"},
		"one series and a book":      {"Stuff/Saga 001.cbz", "Stuff/Saga 002.cbz", "Stuff/Watchmen.cbz"},
		"books only":                 {"Preacher/Gone to Texas.cbz", "Preacher/Dixie Fried.cbz"},
		"only numbers":               {"Akira/001.cbz", "Akira/002.cbz"},
		"a volume folder":            {"Naruto/Volume 1/Kakashi 1.cbz", "Naruto/Volume 1/Sakura 1.cbz"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			addComics(t, root, files...)
			srv := newTestServer(t)
			mustScan(t, srv, root)
			all, _ := srv.Store.ListSeries()
			if len(all) != 1 || all[0].IssueCount != len(files) {
				t.Errorf("%q", library(t, srv.Store))
			}
		})
	}
	// Tags say what the names don't.
	root := t.TempDir()
	tagged(t, root, "Locke/Head Games 01.cbz", "<Series>Locke &amp; Key: Head Games</Series>")
	tagged(t, root, "Locke/Crown of Shadows 01.cbz", "<Series>Locke &amp; Key: Crown of Shadows</Series>")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	if got := library(t, srv.Store); len(got) != 1 {
		t.Errorf("%q", got)
	}
}

// A library from before: the mixed folder is one series in it.
func TestSplittingKeepsWhatAComicHas(t *testing.T) {
	root := t.TempDir()
	for i, f := range []string{"Downloads/Batman 001.cbz", "Downloads/Batman 002.cbz", "Downloads/Saga 001.cbz"} {
		addComic(t, root, f, string(rune('a'+i)))
	}
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	asOldServer(t, srv, root, "Downloads")
	scanTables := []string{
		`INSERT INTO queues (id, name, updated_at) VALUES ('q', 'Q', '2020-01-01')`,
		`INSERT INTO queue_series (queue_id, series_id, position) VALUES ('q', 'downloads', 2)`,
		`INSERT INTO collections (id, name, updated_at) VALUES (1, 'C', '2020-01-01')`,
		`INSERT INTO collection_series (collection_id, series_id) VALUES (1, 'downloads')`,
		`INSERT INTO series_match (series_id, state, dont_match) VALUES ('downloads', 'needs_review', 1)`,
		`INSERT INTO issue_enrichment (issue_id, comicvine_issue_id, title, enriched_at, manual_fields) SELECT id, 3, 'T ' || id, 5, '["title"]' FROM issues`,
		`INSERT INTO issue_match (issue_id, upstream_id, state) SELECT id, 'u' || id, 'confirmed' FROM issues`,
		`INSERT INTO bookmarks (comic_id, page_num, note) SELECT id, 2, 'here' FROM issues`,
		`INSERT INTO reading_progress (comic_id, current_page, total_pages) SELECT id, 3, 20 FROM issues`,
		`INSERT INTO reading_sessions (comic_id, series_id, started_at, ended_at) SELECT id, series_id, '2026-01-01', '2026-01-01' FROM issues`,
		`UPDATE issues SET writer = 'w ' || id, format = 'hc', number = '1' || number`,
	}
	for _, q := range scanTables {
		exec(t, srv, q)
	}
	for range 2 {
		scanAgain(t, srv, root)
		wantLibrary(t, srv.Store, "downloads--batman: Batman 001.cbz, Batman 002.cbz", "downloads--saga: Saga 001.cbz")
		for q, want := range map[string]int{
			`SELECT COUNT(*) FROM issues i JOIN issue_enrichment e ON e.issue_id = i.id AND e.title = 'T ' || i.id WHERE i.writer = 'w ' || i.id AND format = 'hc' AND number IN ('11', '12')`: 3,
			`SELECT COUNT(*) FROM issues i JOIN issue_match m ON m.issue_id = i.id AND upstream_id = 'u' || i.id`:                                                                              3,
			`SELECT COUNT(*) FROM issues i JOIN bookmarks b ON b.comic_id = i.id JOIN reading_progress p ON p.comic_id = i.id`:                                                                 3,
			`SELECT COUNT(*) FROM reading_sessions r JOIN issues i ON i.id = r.comic_id AND i.series_id = r.series_id`:                                                                         3,
			`SELECT COUNT(*) FROM queue_series WHERE position = 2`:                                                                                                                             2,
			`SELECT COUNT(*) FROM collection_series`:                 2,
			`SELECT COUNT(*) FROM series_match WHERE dont_match = 1`: 2,
			`SELECT COUNT(*) FROM queues WHERE updated_at > '2021'`:  1,
		} {
			if n := countOf(t, srv, q); n != want {
				t.Errorf("%d, want %d: %s", n, want, q)
			}
		}
	}
}

func TestMixedFolderWithAMatchOrEditsStaysWhole(t *testing.T) {
	for _, q := range []string{
		`INSERT INTO series_match (series_id, volume_id, state) VALUES ('downloads', '42', 'confirmed')`,
		`UPDATE series SET name = 'My pile'`,
		`INSERT INTO series_genres (series_id, genre) VALUES ('downloads', 'Typed')`,
		`INSERT INTO series_enrichment (series_id, comicvine_volume_id, description, status, enriched_at, manual_fields) VALUES ('downloads', 0, 'typed', 'manual', 1, '["description"]')`,
	} {
		root := t.TempDir()
		addComics(t, root, "Downloads/Batman 001.cbz", "Downloads/Saga 001.cbz")
		srv := newTestServer(t)
		asOldServer(t, srv, root, "Downloads")
		exec(t, srv, q)
		mustScan(t, srv, root)
		wantLibrary(t, srv.Store, "downloads: Batman 001.cbz, Saga 001.cbz")
	}
}

// Downloads held one series, which got a match. Then another lands in it.
func TestMatchedSeriesGetsCompany(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Downloads/Saga 001.cbz", "Downloads/Saga 002.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	exec(t, srv, `INSERT INTO series_match (series_id, volume_id, state) VALUES ('downloads', '42', 'confirmed')`)
	addUserRows(t, srv.Store)
	addComics(t, root, "Downloads/Batman 001.cbz")
	for range 2 {
		mustScan(t, srv, root)
		wantLibrary(t, srv.Store, "downloads--saga: Saga 001.cbz, Saga 002.cbz", "downloads--batman: Batman 001.cbz")
		wantRows(t, srv.Store, "downloads--saga", 2)
		if volumeOf(t, srv, "downloads--saga") != "42" || volumeOf(t, srv, "downloads--batman") != "" {
			t.Error("the match isn't Saga's")
		}
		wantReadable(t, srv)
	}
}

// Task 38.
func TestSeriesInTwoLibraryFolders(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComics(t, a, "Saga/Saga 001.cbz", "Saga/Saga 050.cbz", "Hulk/Hulk 001.cbz")
	addComics(t, b, "Saga/Saga 051.cbz", "Saga/Saga 052.cbz", "Saga/Saga 050.cbz", "Thor/Thor 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, a) // as before: only what a has
	addUserRows(t, srv.Store)
	exec(t, srv, `INSERT INTO series_match (series_id, volume_id, state) VALUES ('saga', '42', 'confirmed')`)
	want := []string{"saga: Saga 001.cbz, Saga 050.cbz, Saga 051.cbz, Saga 052.cbz", "hulk: Hulk 001.cbz", "thor: Thor 001.cbz"}
	mustScan(t, srv, a, b)
	wantLibrary(t, srv.Store, want...)
	wantReadable(t, srv)
	addUserRows(t, srv.Store)
	var sources []sourceInfo
	call(t, srv, "GET", "/sources", "", &sources)
	if len(sources) != 2 || sources[0].SeriesCount != 2 || sources[1].SeriesCount != 2 {
		t.Errorf("sources %+v", sources)
	}
	same := func() {
		t.Helper()
		wantLibrary(t, srv.Store, want...)
		wantRows(t, srv.Store, "saga", 4)
		if volumeOf(t, srv, "saga") != "42" {
			t.Error("the match is gone")
		}
	}
	if joined, err := srv.Store.JoinedSeries("saga"); err != nil || !joined {
		t.Error("renaming the folder would take the series apart")
	}
	mustScan(t, srv, b, a) // the order of the folders doesn't matter
	same()

	// Either disk away: everything stays.
	for _, off := range []string{a, b} {
		store.SetOfflineRoots([]string{off})
		mustScan(t, srv, a, b)
		same()
		store.SetOfflineRoots(nil)
	}
	mustScan(t, srv, a, b)
	same()

	// A comic goes over to the other disk.
	if err := os.Rename(filepath.Join(a, "Saga/Saga 001.cbz"), filepath.Join(b, "Saga/Saga 001.cbz")); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, a, b)
	same()
	wantReadable(t, srv)

	// The first disk leaves LCS for good. What the second has stays.
	mustScan(t, srv, b)
	wantRows(t, srv.Store, "saga", 4) // it has a 50 of its own
	wantReadable(t, srv)
}

// The mount point of the second disk, left behind empty.
func TestSpreadSeriesSurvivesAnEmptyMountPoint(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComics(t, a, "Saga/Saga 001.cbz")
	addComics(t, b, "Saga/Saga 051.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, a, b)
	addUserRows(t, srv.Store)
	os.RemoveAll(filepath.Join(b, "Saga"))
	if holdsLibrary(srv.Store, b) {
		t.Error("an empty folder isn't the library")
	}
	addComics(t, b, "Saga/Saga 051.cbz")
	if !holdsLibrary(srv.Store, b) {
		t.Error("the library is there")
	}
}

func TestTwoRunsWithOneFolderNameStayApart(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComics(t, a, "Batman/Batman 001 (2011).cbz", "Batman/Batman 002 (2011).cbz")
	addComics(t, b, "Batman/Batman 001 (2016).cbz", "Batman/Batman 002 (2016).cbz", "Batman/Batman 003 (2016).cbz")
	srv := newTestServer(t)
	for range 2 {
		mustScan(t, srv, a, b)
		wantLibrary(t, srv.Store, "batman: Batman 001 (2016).cbz, Batman 002 (2016).cbz, Batman 003 (2016).cbz")
	}
	srv = newTestServer(t)
	mustScan(t, srv, a) // the one that's listed stays
	for range 2 {
		mustScan(t, srv, a, b)
		wantLibrary(t, srv.Store, "batman: Batman 001 (2011).cbz, Batman 002 (2011).cbz")
	}
}

func TestSpreadSeriesOtherLayouts(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComics(t, a, "Naruto/Volume 1/Naruto 001.cbz", "Saga 001.cbz", "Hulk/Hulk 001.cbz", "Downloads/Flash 001.cbz", "Downloads/Robin 001.cbz")
	addComics(t, b, "Naruto/Volume 2/Naruto 001.cbz", "Saga 002.cbz", "Hulk 002.cbz", "Downloads/Flash 002.cbz")
	srv := newTestServer(t)
	for range 2 {
		mustScan(t, srv, a, b)
		wantLibrary(t, srv.Store, "naruto: Naruto 001.cbz, Naruto 001.cbz", "saga: Saga 001.cbz, Saga 002.cbz", "hulk: Hulk 001.cbz, Hulk 002.cbz",
			"downloads--flash: Flash 001.cbz, Flash 002.cbz", "downloads--robin: Robin 001.cbz")
		wantReadable(t, srv)
		addUserRows(t, srv.Store)
	}
	wantRows(t, srv.Store, "naruto", 2)
	wantRows(t, srv.Store, "downloads--flash", 2)
}

// The second library folder is taken in by one around it.
func TestSpreadSeriesWhenAFolderIsAddedAroundIt(t *testing.T) {
	a, outer := t.TempDir(), t.TempDir()
	b := filepath.Join(outer, "More")
	addComics(t, a, "Saga/Saga 001.cbz")
	addComics(t, b, "Saga/Saga 051.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, a, b)
	addUserRows(t, srv.Store)
	mustScan(t, srv, a, b, outer)
	wantRows(t, srv.Store, "saga", 2)
	mustScan(t, srv, a, outer) // b itself is out
	wantLibrary(t, srv.Store, "saga: Saga 001.cbz", "more--saga: Saga 051.cbz")
	wantRows(t, srv.Store, "saga", 1)
	wantRows(t, srv.Store, "more--saga", 1)
	wantReadable(t, srv)
}

// A comic that was away while its folder was taken apart gets its match back.
func TestComicAwayDuringSplitComesBack(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Downloads/Batman 001.cbz", "Downloads/Saga 001.cbz", "Downloads/Saga 002.cbz")
	srv := newTestServer(t)
	asOldServer(t, srv, root, "Downloads")
	addUserRows(t, srv.Store)
	at, away := filepath.Join(root, "Downloads/Saga 002.cbz"), filepath.Join(t.TempDir(), "x")
	if err := os.Rename(at, away); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	wantRows(t, srv.Store, "downloads--saga", 1)
	if err := os.Rename(away, at); err != nil {
		t.Fatal(err)
	}
	mustScan(t, srv, root)
	wantRows(t, srv.Store, "downloads--saga", 2)
}

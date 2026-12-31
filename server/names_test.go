package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// namesAndYears is every series as "id: name (year)".
func namesAndYears(t *testing.T, srv *Server) string {
	t.Helper()
	all, err := srv.Store.ListSeries()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range all {
		out = append(out, fmt.Sprintf("%s: %s %d", s.ID, s.Name, s.Year))
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// Tasks 52, 53 and 54.
func TestNumbersRightAfterScanning(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Saga/Saga Vol 1.cbz", "Saga/Saga v02.cbz", "Saga/Saga Vol. 3 (2014).cbz",
		"Wolverine/Wolverine 1 of 4.cbz", "Wolverine/Wolverine 2 of 4.cbz",
		"Batman/Batman 024 Every Epilogue Part 2.cbz", "Batman/Batman 025.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	for id, want := range map[string]string{
		"saga":      "Saga Vol 1.cbz=1, Saga v02.cbz=2, Saga Vol. 3 (2014).cbz=3",
		"wolverine": "Wolverine 1 of 4.cbz=1, Wolverine 2 of 4.cbz=2",
		"batman":    "Batman 024 Every Epilogue Part 2.cbz=24, Batman 025.cbz=25",
	} {
		if got := numbersOf(t, srv, id); got != want {
			t.Errorf("%s: %s", id, got)
		}
	}
}

// A folder of several collected editions is one series, as it was when their
// numbers weren't read.
func TestFolderOfCollectedEditionsStaysWhole(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Books/Saga v01.cbz", "Books/Monstress v01.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "books: Monstress v01.cbz, Saga v01.cbz")
}

// Tasks 55 and 56.
func TestFolderNamesAndYears(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Batman (2016)/Batman 001.cbz", "Saga (2012) (Digital) (Zone Empire)/Saga 001.cbz", "Paper_Girls_(2015)/Paper Girls 001.cbz", "Monster/Monster 001.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	want := "batman-2016: Batman (2016) 2016\nmonster: Monster 0\npaper-girls-2015: Paper Girls (2015) 2015\nsaga-2012-digital-zone-empire: Saga (2012) 2012"
	if got := namesAndYears(t, srv); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	rec := get(srv.NewRouter(), "/library?year_min=2016&year_max=2016")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "batman-2016") || strings.Contains(rec.Body.String(), "monster") {
		t.Errorf("year filter: %d %s", rec.Code, rec.Body)
	}
	if rec := get(srv.NewRouter(), "/facets/year"); !strings.Contains(rec.Body.String(), "2012") {
		t.Errorf("years: %s", rec.Body)
	}

	// A typed name stays through a rename in Finder, any other follows it.
	name := "My Batman"
	if err := srv.Store.UpdateSeriesMetadata("batman-2016", store.SeriesMetadataPatch{Name: &name}); err != nil {
		t.Fatal(err)
	}
	move(t, root, "Batman (2016)", "Batman (2016) (Digital)")
	move(t, root, "Paper_Girls_(2015)", "Paper_Girls_(2015)_(c2c)")
	mustScan(t, srv, root)
	want = "batman-2016-digital: My Batman 2016\nmonster: Monster 0\npaper-girls-2015-c2c: Paper Girls (2015) 2015\nsaga-2012-digital-zone-empire: Saga (2012) 2012"
	if got := namesAndYears(t, srv); got != want {
		t.Errorf("after renames:\n%s\nwant:\n%s", got, want)
	}
}

// The folder's year is the series': a comic without a year isn't given it.
func TestFolderYearIsNotWrittenIntoComics(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Batman (2016)/Batman 050.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	src, err := srv.Store.WritebackSource(store.PathToID("Batman (2016)/Batman 050.cbz"))
	if err != nil || src.CoverYear != 0 || src.StartYear != 2016 {
		t.Errorf("%+v, %v", src, err)
	}
}

// Task 57.
func TestFoldersOfOneIssueAreOneSeries(t *testing.T) {
	for name, tc := range map[string]struct {
		files []string
		want  []string
	}{
		"two": {[]string{"Saga 001 (2012)/Saga 001 (2012) (Digital).cbz", "Saga 002 (2012)/Saga 002 (2012) (Digital).cbz"},
			[]string{"saga: Saga 001 (2012) (Digital).cbz, Saga 002 (2012) (Digital).cbz"}},
		"one alone": {[]string{"Saga 001 (2012)/Saga 001 (2012).cbz"}, []string{"saga-001-2012: Saga 001 (2012).cbz"}},
		"other names inside, in number order": {[]string{"Saga 010 (2012)/a.cbz", "Saga #9/saga-009-digital.cbz", "Saga_002/002.cbz"},
			[]string{"saga: 002.cbz, saga-009-digital.cbz, a.cbz"}},
		"in their series' folder": {[]string{"Saga (2012)/Saga 001 (2012)/Saga 001.cbz", "Saga (2012)/Saga 002 (2012)/Saga 002.cbz", "Saga (2012)/Saga 003.cbz"},
			[]string{"saga-2012: Saga 001.cbz, Saga 002.cbz, Saga 003.cbz"}},
		"below a publisher": {[]string{"Image/Saga 001/Saga 001.cbz", "Image/Saga 002/Saga 002.cbz", "Image/Monstress 001/Monstress 001.cbz"},
			[]string{"image--saga: Saga 001.cbz, Saga 002.cbz", "image--monstress-001: Monstress 001.cbz"}},
		"beside loose ones": {[]string{"Saga 001 (2012)/Saga 001.cbz", "Saga 002.cbz", "Saga 003.cbz"},
			[]string{"saga: Saga 001.cbz, Saga 002.cbz, Saga 003.cbz"}},
		"beside their series": {[]string{"Saga/Saga 001.cbz", "Saga 002 (2012)/Saga 002.cbz", "Saga 001 (2012)/Saga 001 (2012).cbz"},
			[]string{"saga: Saga 001.cbz, Saga 002.cbz"}},
		"numbers of the title": {[]string{"Area 51/Area 51.cbz", "Area 52/Area 52.cbz", "Blade Runner 2049/x.cbz", "Blade Runner 2039/y.cbz"},
			[]string{"area-51: Area 51.cbz", "area-52: Area 52.cbz", "blade-runner-2049: x.cbz", "blade-runner-2039: y.cbz"}},
		"three unpadded": {[]string{"Saga 1/Saga 1.cbz", "Saga 2/Saga 2.cbz", "Saga 3/Saga 3.cbz"}, []string{"saga: Saga 1.cbz, Saga 2.cbz, Saga 3.cbz"}},
		"two runs": {[]string{"Batman 001 (2011)/Batman 001.cbz", "Batman 002 (2011)/Batman 002.cbz", "Batman 001 (2016)/Batman 001.cbz"},
			[]string{"batman-001-2011: Batman 001.cbz", "batman-002-2011: Batman 002.cbz", "batman-001-2016: Batman 001.cbz"}},
		"other comics inside": {[]string{"Saga 001/Monstress 005.cbz", "Saga 002/Saga 002.cbz"},
			[]string{"saga-001: Monstress 005.cbz", "saga-002: Saga 002.cbz"}},
		"annuals and volumes": {[]string{"Batman Annual 001/Batman Annual 001.cbz", "Batman Annual 002/Batman Annual 002.cbz", "Saga v01/Saga v01.cbz", "Saga v02/Saga v02.cbz"},
			[]string{"batman-annual-001: Batman Annual 001.cbz", "batman-annual-002: Batman Annual 002.cbz", "saga-v01: Saga v01.cbz", "saga-v02: Saga v02.cbz"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			addComics(t, root, tc.files...)
			srv := newTestServer(t)
			for range 3 {
				mustScan(t, srv, root)
				wantLibrary(t, srv.Store, tc.want...)
				wantReadable(t, srv)
			}
		})
	}
}

// A series of such folders goes on as new ones come and old ones go.
func TestFoldersOfOneIssueLater(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Batman 001 (2011)/Batman 001 (2011).cbz", "Batman 002 (2011)/Batman 002 (2011).cbz")
	srv := newTestServer(t)
	mustScan(t, srv, root)
	addComics(t, root, "Batman 001 (2016)/Batman 001 (2016).cbz", "Batman 003 (2012)/Batman 003 (2012).cbz", "Batman 002 (2011)/Batman 002 (variant).cbz", "Batman 004.cbz")
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "batman: Batman 001 (2011).cbz, Batman 002 (2011).cbz, Batman 002 (variant).cbz, Batman 003 (2012).cbz, Batman 004.cbz",
		"batman-001-2016: Batman 001 (2016).cbz")
	for _, d := range []string{"Batman 001 (2011)", "Batman 003 (2012)", "Batman 004.cbz"} {
		move(t, root, d, filepath.Join("..", filepath.Base(t.TempDir())+d))
	}
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "batman: Batman 002 (2011).cbz, Batman 002 (variant).cbz", "batman-001-2016: Batman 001 (2016).cbz")
}

// What the server before made of such folders, each a series, moves along.
func TestJoiningFoldersOfOneIssueKeepsWhatTheyHave(t *testing.T) {
	root := t.TempDir()
	var files []string
	for i := 1; i <= 8; i++ {
		files = append(files, fmt.Sprintf("Saga %03d (2012)/Saga %03d.cbz", i, i))
	}
	addComics(t, root, files...)
	srv := newTestServer(t)
	store.SetLibraryRoots([]string{root})
	t.Cleanup(func() { store.SetLibraryRoots(nil) })
	id := func(i int) string { return asOldServer(t, srv, root, fmt.Sprintf("Saga %03d (2012)", i)) }
	var ids []string
	for i := 1; i <= 8; i++ {
		ids = append(ids, id(i))
	}
	exec(t, srv, `INSERT INTO series_match (series_id, volume_id, state, confirmed_by) VALUES (?, '77', 'confirmed', 'human'), (?, '77', 'confirmed', 'human'), (?, '99', 'confirmed', 'human')`, ids[0], ids[1], ids[2])
	exec(t, srv, `INSERT INTO series_match (series_id, state, dont_match) VALUES (?, 'unmatched', 1)`, ids[3])
	name, about := "My favourite", "Typed"
	if err := srv.Store.UpdateSeriesMetadata(ids[4], store.SeriesMetadataPatch{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.UpdateSeriesMetadata(ids[5], store.SeriesMetadataPatch{Description: &about}); err != nil {
		t.Fatal(err)
	}
	exec(t, srv, `INSERT INTO issue_match (issue_id, upstream_id, state) SELECT id, 'u' || id, 'confirmed' FROM issues`)
	exec(t, srv, `INSERT INTO reading_progress (comic_id, current_page, total_pages) SELECT id, 3, 20 FROM issues`)
	exec(t, srv, `INSERT INTO bookmarks (comic_id, page_num, note) SELECT id, 2, 'here' FROM issues`)
	exec(t, srv, `INSERT INTO queues (id, name) VALUES ('q', 'Q')`)
	exec(t, srv, `INSERT INTO queue_series (queue_id, series_id, position) VALUES ('q', ?, 1)`, ids[6])
	for range 2 {
		mustScan(t, srv, root)
		// 3 has another match, 4 is not to be matched, 5 has a name of its own,
		// and what was typed about 6 isn't what 1 has.
		if s, err := srv.Store.GetSeries("saga"); err != nil || s.Name != "Saga" {
			t.Errorf("%+v %v", s, err)
		}
		wantLibrary(t, srv.Store, "saga: Saga 001.cbz, Saga 002.cbz, Saga 007.cbz, Saga 008.cbz",
			"saga-003-2012: Saga 003.cbz", "saga-004-2012: Saga 004.cbz", "saga-005-2012: Saga 005.cbz", "saga-006-2012: Saga 006.cbz")
	}
	count := func(want int, q string, args ...any) {
		t.Helper()
		var n int
		if err := srv.Store.DB().QueryRow(q, args...).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d %v, want %d", q, n, err, want)
		}
	}
	for _, table := range []string{"reading_progress", "bookmarks"} {
		count(8, `SELECT COUNT(*) FROM `+table+` WHERE comic_id IN (SELECT id FROM issues)`)
	}
	count(8, `SELECT COUNT(*) FROM issue_match WHERE state = 'confirmed'`)
	count(1, `SELECT COUNT(*) FROM series_match WHERE series_id = 'saga' AND volume_id = '77' AND state = 'confirmed'`)
	count(1, `SELECT COUNT(*) FROM series_match WHERE series_id = ? AND volume_id = '99'`, ids[2])
	count(1, `SELECT COUNT(*) FROM series_match WHERE series_id = ? AND dont_match = 1`, ids[3])
	count(1, `SELECT COUNT(*) FROM series WHERE id = ? AND name = 'My favourite'`, ids[4])
	count(1, `SELECT COUNT(*) FROM series_enrichment WHERE series_id = ? AND description = 'Typed'`, ids[5])
	count(1, `SELECT COUNT(*) FROM queue_series WHERE series_id = 'saga'`)
}

// Folders that are all matched to other books are series of their own, also the
// first.
func TestFoldersOfOneIssueWithOtherMatchesStayApart(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Saga 001/Saga 001.cbz", "Saga 002/Saga 002.cbz", "Saga 003/Saga 003.cbz")
	srv := newTestServer(t)
	for i, vol := range []string{"1", "2", "2"} {
		id := asOldServer(t, srv, root, fmt.Sprintf("Saga %03d", i+1))
		exec(t, srv, `INSERT INTO series_match (series_id, volume_id, state, confirmed_by) VALUES (?, ?, 'confirmed', 'human')`, id, vol)
	}
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga-001: Saga 001.cbz", "saga: Saga 002.cbz, Saga 003.cbz")
	exec(t, srv, `UPDATE series_match SET volume_id = '3' WHERE series_id = 'saga'`)
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga-001: Saga 001.cbz", "saga: Saga 002.cbz, Saga 003.cbz")

	root = t.TempDir()
	addComics(t, root, "Saga 001 (2012)/Saga 001.cbz", "Saga 002 (2012)/Saga 002.cbz")
	srv = newTestServer(t)
	for _, n := range []string{"1", "2"} {
		id := asOldServer(t, srv, root, "Saga 00"+n+" (2012)")
		exec(t, srv, `INSERT INTO series_match (series_id, volume_id, state, confirmed_by) VALUES (?, ?, 'confirmed', 'human')`, id, n)
	}
	mustScan(t, srv, root)
	wantLibrary(t, srv.Store, "saga-001-2012: Saga 001.cbz", "saga-002-2012: Saga 002.cbz")
}

// Two comics that were both listed stay so, though their names are now read as
// one number.
func TestListedComicsAreNotTakenForCopies(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComics(t, a, "Saga/Saga 1 of 4.cbz", "Saga/Saga 005.cbz")
	addComics(t, b, "Saga/Saga 001 Home.cbz", "Saga/Saga 006.cbz")
	srv := newTestServer(t)
	mustScan(t, srv, a, b)
	wantLibrary(t, srv.Store, "saga: Saga 1 of 4.cbz, Saga 005.cbz, Saga 006.cbz")
	exec(t, srv, `INSERT INTO issues (id, series_id, filename, number, position, root) VALUES (?, 'saga', 'Saga 001 Home.cbz', '', 9, ?)`, store.PathToID("Saga/Saga 001 Home.cbz"), b)
	for range 2 {
		mustScan(t, srv, a, b)
		if s, _ := srv.Store.GetSeries("saga"); s.IssueCount != 4 {
			t.Errorf("%d comics listed", s.IssueCount)
		}
	}
}

// Task 58.
func TestScanStatusCountsTuckedAnnuals(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Batman (2016)/Batman 001 (2016).cbz", "Batman (2016)/Batman 002 (2016).cbz",
		"Batman Annual (2016)/Batman Annual 001 (2016).cbz", "Saga/Saga 001.cbz")
	srv := newTestServer(t)
	snap := mustScan(t, srv, root)
	var got struct {
		Tucked int `json:"tucked_annuals"`
	}
	srv.Admin = &admin.Admin{ScanState: &admin.ScanState{}}
	rec := get(srv.NewRouter(), "/library/refresh/status")
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Tucked != 1 {
		t.Errorf("%d %s: %+v %v", rec.Code, rec.Body, got, err)
	}
	if !slices.ContainsFunc(snap.LogEntries, func(e admin.ScanLogEntry) bool { return strings.Contains(fmt.Sprintf("%+v", e), "doesn't count: 1") }) {
		t.Errorf("log: %+v", snap.LogEntries)
	}
}

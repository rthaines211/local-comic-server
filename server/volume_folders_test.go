package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func TestClassifyFolder(t *testing.T) {
	cases := []struct {
		name, parent string
		kind         folderKind
		volume       float64
	}{
		{"Volume 1", "Naruto", volumeFolder, 1},
		{"volume 01", "Naruto", volumeFolder, 1},
		{"Vol. 12", "Naruto", volumeFolder, 12},
		{"v03", "Naruto", volumeFolder, 3},
		{"Volume 10.5", "Naruto", volumeFolder, 10.5},
		{"Volume 1 - The Tests of the Ninja", "Naruto", volumeFolder, 1},
		{"Naruto v01", "Naruto", volumeFolder, 1},
		{"Naruto - Volume 01 (Digital) [Viz]", "Naruto (1999)", volumeFolder, 1},
		{"Season 2", "Tower of God", volumeFolder, 2},
		{"Tome 4", "Lanfeust", volumeFolder, 4},
		{"Volumes", "Naruto", plainFolder, 0},
		{"Chapters", "Naruto", plainFolder, 0},
		{"Specials", "Naruto", specialsFolder, 0},
		{"Naruto Specials", "Naruto", specialsFolder, 0},
		// A year makes it a run of its own.
		{"Batman Vol. 2 (2011)", "Batman", ownSeries, 0},
		{"Volume 2 (2011)", "Batman", ownSeries, 0},
		{"v2016", "Batman", ownSeries, 0},
		{"Batman Vol 2 2011", "Batman", ownSeries, 0},
		// Unless the folder above is the run.
		{"Batman Vol. 2 (2017)", "Batman (2016)", volumeFolder, 2},
		{"Naruto (1999) v01", "Naruto (1999)", volumeFolder, 1},
		{"2001 Nights v01", "2001 Nights", volumeFolder, 1},
		// Other series, other words.
		{"Annuals", "Batman", ownSeries, 0},
		{"Naruto Gaiden v01", "Naruto", ownSeries, 0},
		{"Narutos v01", "Naruto", ownSeries, 0},
		{"V for Vendetta", "DC", ownSeries, 0},
		{"Voltron 1", "Dynamite", ownSeries, 0},
		{"Saga", "Image", ownSeries, 0},
	}
	for _, c := range cases {
		kind, volume := classifyFolder(c.name, c.parent)
		if kind != c.kind || volume != c.volume {
			t.Errorf("classifyFolder(%q, %q) = %v %v, want %v %v", c.name, c.parent, kind, volume, c.kind, c.volume)
		}
	}
}

func scan(t *testing.T, srv *Server, roots ...string) {
	t.Helper()
	srv.ComicDirs = roots
	if err := ScanLibrary(roots, srv.Store, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
}

func seriesIDs(t *testing.T, st *store.Store) []string {
	t.Helper()
	ids, err := st.ListSeriesIDs()
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func wantSeries(t *testing.T, st *store.Store, want ...string) {
	t.Helper()
	got := map[string]bool{}
	for _, id := range seriesIDs(t, st) {
		got[id] = true
	}
	w := map[string]bool{}
	for _, id := range want {
		w[id] = true
	}
	if !reflect.DeepEqual(got, w) {
		t.Fatalf("series = %v, want %v", got, want)
	}
}

// issuePaths lists a series' comics in order, relative to their library folder.
func issuePaths(t *testing.T, st *store.Store, id string) []string {
	t.Helper()
	issues, err := st.ListIssues(id)
	if err != nil {
		t.Fatal(err)
	}
	s, err := st.GetSeries(id)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := store.RootOf(s.FolderPath)
	var out []string
	for _, iss := range issues {
		rel, _ := filepath.Rel(root, filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename))
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

func joinServer(t *testing.T) *Server {
	t.Helper()
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	t.Cleanup(func() { store.SetLibraryRoots(nil) })
	return srv
}

func TestScanJoinsKavitaFolders(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root,
		"Naruto/Volume 10/Naruto Ch 82.cbz",
		"Naruto/Volume 2/Naruto Ch 10.cbz",
		"Naruto/Volume 2/Naruto Ch 9.cbz",
		"Naruto/Volume 1/Naruto Ch 1.cbz",
		"Naruto/Volume 1/Specials/Naruto Omake SP01.cbz",
		"Naruto/Specials/Artbook SP02.cbz",
		"Naruto/Naruto Ch 700.cbz",
		"Naruto/Naruto v11.cbz",
		"Saga (2012)/Saga 001.cbz",
	)
	scan(t, srv, root)
	wantSeries(t, srv.Store, "naruto", "saga-2012")
	want := []string{
		"Naruto/Volume 1/Naruto Ch 1.cbz",
		"Naruto/Volume 2/Naruto Ch 9.cbz",
		"Naruto/Volume 2/Naruto Ch 10.cbz",
		"Naruto/Volume 10/Naruto Ch 82.cbz",
		"Naruto/Naruto v11.cbz",
		"Naruto/Naruto Ch 700.cbz",
		"Naruto/Specials/Artbook SP02.cbz",
		"Naruto/Volume 1/Specials/Naruto Omake SP01.cbz",
	}
	if got := issuePaths(t, srv.Store, "naruto"); !reflect.DeepEqual(got, want) {
		t.Fatalf("issues = %q\nwant %q", got, want)
	}
	s, _ := srv.Store.GetSeries("naruto")
	if s.Name != "Naruto" || s.IssueCount != 8 || s.FolderPath != filepath.Join(root, "Naruto") || s.CoverPath != "Naruto/Volume 1/Naruto Ch 1.cbz" {
		t.Errorf("series = %+v", s)
	}
	if _, err := os.Stat(filepath.Join(srv.CoverDir, "series_naruto.jpg")); err != nil {
		t.Errorf("no cover: %v", err)
	}
	issues, _ := srv.Store.ListIssues("naruto")
	for _, iss := range issues {
		if _, err := srv.resolveComicPath(iss.ID); err != nil {
			t.Errorf("%s doesn't open: %v", iss.Filename, err)
		}
		if strings.Contains(iss.Filename, "SP0") && iss.Number != "" {
			t.Errorf("special %s has number %q", iss.Filename, iss.Number)
		}
	}

	// Nothing changed: the next scan rewrites nothing.
	before, _ := srv.Store.GetSeries("naruto")
	if _, err := srv.Store.DB().Exec(`DELETE FROM pipeline_pending`); err != nil {
		t.Fatal(err)
	}
	scan(t, srv, root)
	after, _ := srv.Store.GetSeries("naruto")
	if pending, _ := srv.Store.ListPipelinePending(); len(pending) != 0 || !before.UpdatedAt.Equal(after.UpdatedAt) {
		t.Errorf("rescan changed the series: pending %v, %v -> %v", pending, before.UpdatedAt, after.UpdatedAt)
	}
}

// Numbers start again in each volume: every comic stays listed.
func TestScanJoinKeepsRepeatedNumbers(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root,
		"One/Volume 1/Chapter 1.cbz", "One/Volume 1/Chapter 2.cbz",
		"One/Volume 2/Chapter 1.cbz", "One/Volume 2/Chapter 2.cbz",
		"Two/Volume 1/Two.cbz", "Two/Volume 2/Two.cbz",
	)
	scan(t, srv, root)
	wantSeries(t, srv.Store, "one", "two")
	if got := issuePaths(t, srv.Store, "one"); len(got) != 4 {
		t.Errorf("issues = %q", got)
	}
	// A comic alone in its volume folder, with no number anywhere, takes the volume's.
	issues, _ := srv.Store.ListIssues("two")
	if len(issues) != 2 || issues[0].Number != "1" || issues[1].Number != "2" {
		t.Errorf("two = %+v", issues)
	}
}

func TestScanLeavesOtherFoldersApart(t *testing.T) {
	srv := joinServer(t)
	root, other := t.TempDir(), t.TempDir()
	addComics(t, root,
		"Batman/Batman Vol. 1 (1940)/Batman 1.cbz",
		"Batman/Batman Vol. 2 (2011)/Batman 1.cbz",
		"Batman/Annuals/Batman Annual 1.cbz",
		"Superman/Annuals/Superman Annual 1.cbz",
		"Marvel/Specials/Holiday.cbz", // a publisher's folder, not a series
		"Volume 1/Loose 1.cbz",        // directly in the library folder
		"ナルト/Volume 1/a.cbz",          // a series like any other
		"Split/Volume 1/Split 1.cbz",
	)
	addComics(t, other, "Split/Volume 2/Split 2.cbz") // the same series in another library folder
	scan(t, srv, root, other)
	wantSeries(t, srv.Store, "batman--batman-vol-1-1940", "batman--batman-vol-2-2011", "batman--annuals",
		"superman--annuals", "marvel--specials", "volume-1", store.SlugifyName("ナルト"), "split")
	for _, id := range seriesIDs(t, srv.Store) {
		want := 1
		if id == "split" {
			want = 2
		}
		if got := issuePaths(t, srv.Store, id); len(got) != want {
			t.Errorf("%s = %q", id, got)
		}
	}
}

// The same volume in two library folders: one is listed, every scan the same one.
// A volume that only one of them has is listed too.
func TestScanJoinSameVolumeInTwoRoots(t *testing.T) {
	srv := joinServer(t)
	a, b := t.TempDir(), t.TempDir()
	addComics(t, a, "Naruto/Volume 1/Naruto Ch 1.cbz")
	addComics(t, b, "Naruto/Volume 1/Naruto Ch 1.cbz", "Naruto/Volume 2/Naruto Ch 2.cbz")
	for i := 0; i < 3; i++ {
		scan(t, srv, a, b)
		wantSeries(t, srv.Store, "naruto")
		if got := issuePaths(t, srv.Store, "naruto"); len(got) != 2 {
			t.Fatalf("scan %d: issues = %q", i, got)
		}
		if i == 0 {
			addUserRows(t, srv.Store)
		}
		wantRows(t, srv.Store, "naruto", 2)
	}
}

// The server before made a series of the second library folder's volumes.
func TestScanJoinsVolumesListedApart(t *testing.T) {
	for _, match := range []bool{false, true} {
		srv := joinServer(t)
		a, b := t.TempDir(), t.TempDir()
		addComics(t, a, "Naruto/Volume 1/Naruto Ch 1.cbz")
		addComics(t, b, "Naruto/Volume 2/Naruto Ch 1.cbz")
		scan(t, srv, a)
		asBefore(t, srv, b, "Naruto/Volume 2")
		addUserRows(t, srv.Store)
		if match { // to another book than the rest
			mustExec(t, srv.Store, `INSERT INTO series_match (series_id, volume_id, state) VALUES ('naruto', '1', 'confirmed'), ('naruto--volume-2', '2', 'confirmed')`)
		}
		for range 2 {
			scan(t, srv, a, b)
			if match {
				wantSeries(t, srv.Store, "naruto", "naruto--volume-2")
				wantRows(t, srv.Store, "naruto--volume-2", 1)
			} else {
				wantSeries(t, srv.Store, "naruto")
				wantRows(t, srv.Store, "naruto", 2)
			}
			wantReadable(t, srv)
		}
	}
}

// asBefore stores root's folders the way every scan did before volume
// folders were joined: each folder with comics is a series.
func asBefore(t *testing.T, srv *Server, root string, folders ...string) {
	t.Helper()
	store.SetLibraryRoots([]string{root})
	for _, rel := range folders {
		dir := filepath.Join(root, rel)
		comics, err := listComics(dir)
		if err != nil {
			t.Fatal(err)
		}
		e := seriesEntry{name: filepath.Base(dir), dir: dir, comics: comics, root: root}
		times := map[string]int64{}
		fileSizes{}.add(dir, comics, times)
		if err := srv.Store.UpsertSeries(store.Series{ID: entryID(e), Name: e.name, FolderPath: dir, IssueCount: len(comics), CreatedAt: oldestMtime(e, times)}); err != nil {
			t.Fatal(err)
		}
		var issues []store.Issue
		for i, f := range e.files(quietly) {
			issues = append(issues, store.Issue{ID: f.id(), Filename: f.name, Number: nameNumber(f.name), Position: i})
		}
		if err := srv.Store.ReplaceIssues(entryID(e), issues); err != nil {
			t.Fatal(err)
		}
	}
}

func mustExec(t *testing.T, st *store.Store, qs ...string) {
	t.Helper()
	for _, q := range qs {
		if _, err := st.DB().Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func queryInt(t *testing.T, st *store.Store, q string) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// The upgrade: what the user had on the separate folders is on the joined series.
func TestScanJoinKeepsExistingLibrary(t *testing.T) {
	srv := joinServer(t)
	st := srv.Store
	root := t.TempDir()
	addComics(t, root,
		"Naruto/Volume 1/Naruto Ch 1.cbz", "Naruto/Volume 1/Naruto Ch 2.cbz",
		"Naruto/Volume 2/Naruto Ch 3.cbz", "Naruto/Specials/Omake.cbz", "Saga (2012)/Saga 1.cbz")
	asBefore(t, srv, root, "Naruto/Volume 1", "Naruto/Volume 2", "Naruto/Specials", "Saga (2012)")
	wantSeries(t, st, "naruto--volume-1", "naruto--volume-2", "naruto--specials", "saga-2012")
	addUserRows(t, st)
	mustExec(t, st,
		`INSERT INTO bookmarks(comic_id, page_num, note) SELECT id, 4, 'here' FROM issues`,
		`INSERT INTO reading_sessions(comic_id, series_id, started_at, ended_at, pages_read, duration_s) SELECT id, series_id, '2026-12-01 10:00:00', '2026-12-01 10:10:00', 10, 600 FROM issues`,
		`INSERT INTO issue_enrichment(issue_id, comicvine_issue_id, title, enriched_at) SELECT id, 7, 'A title', 1 FROM issues`,
		`INSERT INTO queues(id, name, updated_at) VALUES('q', 'Next', '2026-01-01 00:00:00')`,
		`INSERT INTO queue_series(queue_id, series_id, position) VALUES('q', 'naruto--volume-1', 0), ('q', 'naruto--volume-2', 1), ('q', 'saga-2012', 2)`,
		`INSERT INTO collections(id, name) VALUES(1, 'Manga')`,
		`INSERT INTO collection_series(collection_id, series_id) VALUES(1, 'naruto--volume-2')`,
		// Volume 2 is the matched one, with a publisher typed in by hand.
		`INSERT INTO series_match(series_id, source, volume_id, state, confirmed_by) VALUES('naruto--volume-2', 'comicvine', '99', 'confirmed', 'human')`,
		`INSERT INTO series_enrichment(series_id, comicvine_volume_id, publisher, start_year, status, enriched_at, volume_name, manual_fields) VALUES('naruto--volume-2', 99, 'My Viz', 1999, 'matched', 1, 'Naruto', '["publisher"]')`,
		`INSERT INTO series_match(series_id, source, volume_id, state) VALUES('naruto--volume-1', 'comicvine', '', 'no_match')`,
	)
	issueIDs := queryInt(t, st, `SELECT COUNT(*) FROM issues`)

	scan(t, srv, root)
	wantSeries(t, st, "naruto", "saga-2012")
	wantRows(t, st, "naruto", 4)
	wantRows(t, st, "saga-2012", 1)
	if n := queryInt(t, st, `SELECT COUNT(*) FROM issues`); n != issueIDs {
		t.Errorf("issues = %d, want %d", n, issueIDs)
	}
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM bookmarks b JOIN issues i ON i.id = b.comic_id WHERE i.series_id = 'naruto'`:                 4,
		`SELECT COUNT(*) FROM reading_sessions WHERE series_id = 'naruto'`:                                                 4,
		`SELECT COUNT(*) FROM issue_enrichment e JOIN issues i ON i.id = e.issue_id WHERE i.series_id = 'naruto'`:          4,
		`SELECT COUNT(*) FROM queue_series WHERE queue_id = 'q'`:                                                           2,
		`SELECT position FROM queue_series WHERE series_id = 'naruto'`:                                                     0,
		`SELECT COUNT(*) FROM queues WHERE updated_at > '2026-01-01 00:00:00'`:                                             1,
		`SELECT COUNT(*) FROM collection_series WHERE series_id = 'naruto'`:                                                1,
		`SELECT COUNT(*) FROM series_match WHERE series_id = 'naruto' AND volume_id = '99' AND state = 'confirmed'`:        1,
		`SELECT COUNT(*) FROM series_enrichment WHERE series_id = 'naruto' AND publisher = 'My Viz' AND start_year = 1999`: 1,
	} {
		if got := queryInt(t, st, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	// Files are where they were.
	if _, err := os.Stat(filepath.Join(root, "Naruto/Volume 1/Naruto Ch 1.cbz")); err != nil {
		t.Error(err)
	}

	// A volume bought later joins, and the match stays.
	addComics(t, root, "Naruto/Volume 3/Naruto Ch 4.cbz")
	scan(t, srv, root)
	wantSeries(t, st, "naruto", "saga-2012")
	if got := issuePaths(t, st, "naruto"); len(got) != 5 || got[3] != "Naruto/Volume 3/Naruto Ch 4.cbz" {
		t.Errorf("issues = %q", got)
	}
	if queryInt(t, st, `SELECT COUNT(*) FROM series_match WHERE series_id = 'naruto' AND state = 'confirmed'`) != 1 {
		t.Error("match lost")
	}
}

// Joining to a series that has comics of its own keeps that series' row.
func TestScanJoinsIntoExistingSeries(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root, "Naruto/Naruto Ch 9.cbz", "Naruto/Volume 1/Naruto Ch 1.cbz")
	asBefore(t, srv, root, "Naruto", "Naruto/Volume 1")
	addUserRows(t, srv.Store)
	mustExec(t, srv.Store,
		`UPDATE series SET name = 'My name' WHERE id = 'naruto'`,
		`INSERT INTO series_match(series_id, source, volume_id, state) VALUES('naruto--volume-1', 'comicvine', '99', 'confirmed')`)
	scan(t, srv, root)
	wantSeries(t, srv.Store, "naruto")
	wantRows(t, srv.Store, "naruto", 2)
	if s, _ := srv.Store.GetSeries("naruto"); s.Name != "My name" {
		t.Errorf("name = %q", s.Name)
	}
	if m, err := srv.Store.GetSeriesMatch("naruto"); err != nil || m.VolumeID != "99" {
		t.Errorf("match = %+v, %v", m, err)
	}
}

// Folders matched to different books, or edited apart, stay separate series:
// joining them would throw one's match or edits away.
func TestScanJoinKeepsDifferentBooksApart(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root, "Batman/Vol. 1/Batman 1.cbz", "Batman/Vol. 2/Batman 1.cbz", "Batman/Vol. 3/Batman 1.cbz", "Batman/Vol. 4/Batman 1.cbz")
	asBefore(t, srv, root, "Batman/Vol. 1", "Batman/Vol. 2", "Batman/Vol. 3", "Batman/Vol. 4")
	addUserRows(t, srv.Store)
	mustExec(t, srv.Store,
		`INSERT INTO series_match(series_id, source, volume_id, state) VALUES('batman--vol-1', 'comicvine', '796', 'confirmed'), ('batman--vol-2', 'comicvine', '42721', 'confirmed')`,
		`INSERT INTO series_enrichment(series_id, comicvine_volume_id, description, status, enriched_at, manual_fields) VALUES('batman--vol-4', 0, 'Mine', 'manual', 1, '["description"]')`)
	for i := 0; i < 2; i++ { // and it stays that way
		scan(t, srv, root)
		wantSeries(t, srv.Store, "batman", "batman--vol-2", "batman--vol-4")
		wantRows(t, srv.Store, "batman", 2)
		wantRows(t, srv.Store, "batman--vol-2", 1)
		wantRows(t, srv.Store, "batman--vol-4", 1)
	}
	for id, vol := range map[string]string{"batman": "796", "batman--vol-2": "42721"} {
		if m, err := srv.Store.GetSeriesMatch(id); err != nil || m.VolumeID != vol {
			t.Errorf("%s match = %+v, %v", id, m, err)
		}
	}
}

// A volume folder that can't be read keeps the whole series as it is.
func TestScanJoinUnreadableVolume(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root, "Naruto/Volume 1/Naruto Ch 1.cbz", "Naruto/Volume 2/Naruto Ch 2.cbz")
	fail := filepath.Join(root, "Naruto/Volume 2")
	readComicDir = func(dir string) ([]os.DirEntry, error) {
		if dir == fail {
			return nil, os.ErrPermission
		}
		return os.ReadDir(dir)
	}
	t.Cleanup(func() { readComicDir = os.ReadDir })

	// Before the join: volume 2's own row must survive.
	readable := readComicDir
	readComicDir = os.ReadDir
	asBefore(t, srv, root, "Naruto/Volume 1", "Naruto/Volume 2")
	addUserRows(t, srv.Store)
	readComicDir = readable
	scan(t, srv, root)
	wantRows(t, srv.Store, "naruto--volume-2", 1)
	wantRows(t, srv.Store, "naruto", 1)

	readComicDir = os.ReadDir
	scan(t, srv, root)
	wantSeries(t, srv.Store, "naruto")
	wantRows(t, srv.Store, "naruto", 2)

	// After it: the series keeps both volumes.
	readComicDir = readable
	addComics(t, root, "Naruto/Volume 3/Naruto Ch 3.cbz")
	scan(t, srv, root)
	wantSeries(t, srv.Store, "naruto")
	wantRows(t, srv.Store, "naruto", 2)
}

func TestScanJoinFolderCaseChange(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root, "Naruto/volume 1/Naruto Ch 1.cbz", "Naruto/Naruto Ch 2.cbz")
	scan(t, srv, root)
	addUserRows(t, srv.Store)
	for _, mv := range [][2]string{{"Naruto/volume 1", "Naruto/Volume 1"}, {"Naruto", "NARUTO"}} {
		if err := os.Rename(filepath.Join(root, mv[0]), filepath.Join(root, mv[1])); err != nil {
			t.Fatal(err)
		}
		scan(t, srv, root)
		wantSeries(t, srv.Store, "naruto")
		wantRows(t, srv.Store, "naruto", 2)
	}
	if got := issuePaths(t, srv.Store, "naruto"); got[0] != "NARUTO/Volume 1/Naruto Ch 1.cbz" {
		t.Errorf("issues = %q", got)
	}
}

// Taking the volumes away again leaves the rest as it would have been.
func TestScanSplitsWhenVolumesGo(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root, "Naruto/Volume 1/Naruto Ch 1.cbz", "Naruto/Specials/Omake.cbz")
	scan(t, srv, root)
	addUserRows(t, srv.Store)
	if err := os.RemoveAll(filepath.Join(root, "Naruto/Volume 1")); err != nil {
		t.Fatal(err)
	}
	scan(t, srv, root)
	wantSeries(t, srv.Store, "naruto--specials")
	wantRows(t, srv.Store, "naruto--specials", 1)
}

// Twins ("Rook Exodus" beside "Rook: Exodus") with volume folders: the same
// issue of the same volume is listed once, the same number of another volume
// is not that issue.
func TestScanJoinTwins(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root,
		"Rook- Exodus/Volume 1/Rook 1.cbz", "Rook- Exodus/Volume 2/Rook 1.cbz",
		"Rook Exodus/Volume 2/Rook 1.cbz", "Rook Exodus/Volume 3/Rook 1.cbz")
	scan(t, srv, root)
	wantSeries(t, srv.Store, "rook-exodus")
	if got := issuePaths(t, srv.Store, "rook-exodus"); len(got) != 3 {
		t.Errorf("issues = %q", got)
	}
}

func TestJoinedSeriesRefusesRenames(t *testing.T) {
	srv := joinServer(t)
	root := t.TempDir()
	addComics(t, root, "Naruto/Naruto Ch 2.cbz", "Naruto/Volume 1/Naruto Ch 1.cbz")
	scan(t, srv, root)
	for path, h := range map[string]http.HandlerFunc{
		"/series/naruto/rename-folder":  srv.HandleRenameFolder,
		"/series/naruto/apply-template": srv.HandleApplyTemplate,
	} {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"name":"Boruto"}`))
		req.SetPathValue("id", "naruto")
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "several folders") {
			t.Errorf("%s = %d %s", path, rec.Code, rec.Body)
		}
	}
	// One comic in a volume folder can still be renamed, as before.
	id := store.PathToID("Naruto/Volume 1/Naruto Ch 1.cbz")
	if srv.isTwinFolderComic(id) {
		t.Error("a volume folder is taken for a downloader's twin")
	}
}

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// addComic makes a comic whose size says which one it is.
func addComic(t *testing.T, root, rel, what string) {
	t.Helper()
	addComics(t, root, rel)
	f, err := os.OpenFile(filepath.Join(root, rel), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := 0
	for i, c := range what {
		n += (i + 1) * int(c)
	}
	f.WriteString(strings.Repeat("x", n)) // zip readers skip it
}

func move(t *testing.T, root, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, to)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, from), filepath.Join(root, to)); err != nil {
		t.Fatal(err)
	}
}

// fillRows gives every series and issue everything a user or a match can add.
func fillRows(t *testing.T, st *store.Store) {
	t.Helper()
	for _, q := range []string{
		`UPDATE series SET writer = 'typed ' || id, publisher = 'P ' || id, year = 1999`,
		`UPDATE issues SET number = 'n' || position, format = 'hc', writer = 'w ' || id, penciller = 'p'`,
		`INSERT INTO series_match (series_id, volume_id, state, confidence, candidates, confirmed_by) SELECT id, '4' || id, 'confirmed', 0.75, '[{"id":1}]', 'human' FROM series`,
		`INSERT INTO series_enrichment (series_id, comicvine_volume_id, description, status, enriched_at, manual_fields) SELECT id, 9, 'typed "' || id || '"', 'done', 5, '["description"]' FROM series`,
		`INSERT OR REPLACE INTO enrichment_state (series_id, status, chosen_volume_id) SELECT id, 'matched', 9 FROM series`,
		`INSERT OR REPLACE INTO series_genres (series_id, genre) SELECT id, 'G ' || id FROM series`,
		`INSERT INTO issue_match (issue_id, upstream_id, state) SELECT id, 'u' || id, 'confirmed' FROM issues`,
		`INSERT INTO issue_enrichment (issue_id, comicvine_issue_id, title, enriched_at, manual_fields, page_count) SELECT id, 3, 'T ' || id, 5, '["title"]', 22.0 FROM issues`,
		`INSERT OR REPLACE INTO issue_file_dates (issue_id, date, title, summary, problem, vine_issue, pages, arcs, characters, teams, size, mtime) SELECT id, '1999-01', 'F ' || id, 'S', '', 317966, 1, '[]', '[]', '[]', size, mtime FROM issues`,
		`INSERT INTO reading_progress (comic_id, current_page, total_pages) SELECT id, 3, 20 FROM issues`,
		`INSERT INTO bookmarks (comic_id, page_num, note) SELECT id, 2, 'here' FROM issues`,
		`INSERT INTO queues (id, name) VALUES ('q', 'Q')`,
		`INSERT INTO queue_series (queue_id, series_id, position) SELECT 'q', id, 1 FROM series`,
		`INSERT INTO collections (id, name) VALUES (1, 'C')`,
		`INSERT INTO collection_series (collection_id, series_id) SELECT 1, id FROM series`,
		`INSERT INTO reading_sessions (comic_id, series_id, started_at, ended_at) SELECT id, series_id, '2026-01-01', '2026-01-01' FROM issues`,
	} {
		if _, err := st.DB().Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// dumpRows is what the library holds, a line per row. Sync times are left out.
func dumpRows(t *testing.T, st *store.Store) string {
	t.Helper()
	var lines []string
	for _, table := range []string{"series", "issues", "series_match", "series_enrichment", "enrichment_state", "series_genres",
		"series_annuals", "issue_match", "issue_enrichment", "issue_file_dates", "reading_progress", "bookmarks",
		"queue_series", "collection_series", "reading_sessions", "annual_order"} {
		rows, err := st.DB().Query(`SELECT * FROM ` + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			for i := range vals {
				vals[i] = new(any)
			}
			if err := rows.Scan(vals...); err != nil {
				t.Fatal(err)
			}
			line := table + ":"
			for i, c := range cols {
				if c != "updated_at" && c != "changed_at" && !(c == "id" && (table == "bookmarks" || table == "reading_sessions")) {
					line += fmt.Sprintf(" %s=%#v", c, *(vals[i].(*any)))
				}
			}
			lines = append(lines, line)
		}
		rows.Close()
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func wantDump(t *testing.T, st *store.Store, want string) {
	t.Helper()
	got := dumpRows(t, st)
	if got == want {
		return
	}
	g, w := map[string]bool{}, map[string]bool{}
	for _, l := range strings.Split(got, "\n") {
		g[l] = true
	}
	for _, l := range strings.Split(want, "\n") {
		w[l] = true
		if !g[l] {
			t.Errorf("lost:  %s", l)
		}
	}
	for l := range g {
		if !w[l] {
			t.Errorf("extra: %s", l)
		}
	}
}

// moved rewrites a dump to what it should be after files moved: pairs of old
// and new series ids, folders and comic paths, in that order.
func moved(dump string, pairs ...string) string {
	args := make([]string, 0, len(pairs))
	for i := 0; i < len(pairs); i += 2 {
		args = append(args, pairs[i], pairs[i+1])
	}
	return sortLines(strings.NewReplacer(args...).Replace(dump))
}

func sortLines(s string) string {
	l := strings.Split(s, "\n")
	sort.Strings(l)
	return strings.Join(l, "\n")
}

func scanned(t *testing.T, roots ...string) *Server {
	t.Helper()
	srv := newTestServer(t)
	srv.CoverDir = t.TempDir()
	t.Cleanup(func() { store.SetLibraryRoots(nil) })
	scanAgain(t, srv, roots...)
	return srv
}

func exec(t *testing.T, srv *Server, q string, args ...any) {
	t.Helper()
	if _, err := srv.Store.DB().Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// --- Taking a comics folder out and putting it back.

func TestFolderRemovedAndAddedAgainKeepsEverything(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComic(t, a, "Batman (2016)/Batman 001.cbz", "a")
	addComic(t, b, "Saga/Saga 001.cbz", "b")
	addComic(t, b, "Saga/Saga 002.cbz", "c")
	addComic(t, b, "Batman Annual (2016)/Batman Annual 001.cbz", "d")
	addComic(t, b, "Manga/Naruto/Volume 1/Naruto 001.cbz", "e")
	addComic(t, b, "Manga/Naruto/Volume 2/Naruto 002.cbz", "f")
	addComic(t, b, "Loose 001.cbz", "g")
	srv := scanned(t, a, b)
	fillRows(t, srv.Store)
	if err := srv.Store.SetAnnualParent("batman-annual-2016", "saga"); err != nil { // an odd choice, so the user's own
		t.Fatal(err)
	}
	if err := srv.Store.SetReadAfter(store.PathToID("Batman Annual (2016)/Batman Annual 001.cbz"), store.PathToID("Saga/Saga 001.cbz")); err != nil {
		t.Fatal(err)
	}
	scanAgain(t, srv, a, b)
	before := dumpRows(t, srv.Store)

	for range 2 { // and once more
		for range 3 {
			scanAgain(t, srv, a)
		}
		for _, id := range []string{"saga", "batman-annual-2016", "manga--naruto", "loose"} {
			wantGone(t, srv.Store, id)
		}
		scanAgain(t, srv, a, b)
		wantDump(t, srv.Store, before)
	}
	// Devices hear of it: they dropped the series.
	list, err := srv.Store.ListSeriesUpdatedSince(0)
	if err != nil || len(list) != 5 {
		t.Errorf("%d series to sync, %v", len(list), err)
	}
}

// The annual is in one folder and the series it's shown in is in the other.
func TestAnnualChoiceSurvivesEitherFolderBeingAway(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComic(t, a, "Hulk Annual/Hulk Annual 001.cbz", "a")
	addComic(t, b, "Odd/Odd 001.cbz", "b")
	srv := scanned(t, a, b)
	check := func(when string) {
		t.Helper()
		links, err := srv.Store.ListAnnualLinks()
		if err != nil || len(links) != 1 || links[0].AnnualID != "hulk-annual" || links[0].ParentID != "odd" || !links[0].ByUser {
			t.Errorf("%s: links = %+v, %v", when, links, err)
		}
	}
	if err := srv.Store.SetAnnualParent("hulk-annual", "odd"); err != nil {
		t.Fatal(err)
	}
	scanAgain(t, srv, a)
	scanAgain(t, srv, a, b)
	check("series away")
	scanAgain(t, srv, b)
	scanAgain(t, srv, a, b)
	check("annual away")
	empty := t.TempDir()
	scanAgain(t, srv, a, empty)
	scanAgain(t, srv, empty)
	scanAgain(t, srv, a, empty)
	scanAgain(t, srv, a, b)
	check("both away, back one by one")
}

func TestChoiceMadeWhileTheSeriesWasAwayWins(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComic(t, a, "Hulk Annual/Hulk Annual 001.cbz", "a")
	addComic(t, a, "Thor/Thor 001.cbz", "c")
	addComic(t, b, "Odd/Odd 001.cbz", "b")
	srv := scanned(t, a, b)
	srv.Store.SetAnnualParent("hulk-annual", "odd")
	scanAgain(t, srv, a)
	if err := srv.Store.SetAnnualParent("hulk-annual", "thor"); err != nil {
		t.Fatal(err)
	}
	scanAgain(t, srv, a, b)
	if p, _ := srv.Store.AnnualParents(); p["hulk-annual"] != "thor" {
		t.Errorf("parents = %v", p)
	}
}

// The drive comes back under another name ("Comics-1").
func TestFolderAddedAgainUnderAnotherPathKeepsEverything(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComic(t, a, "Batman/Batman 001.cbz", "a")
	addComic(t, b, "Saga/Saga 001.cbz", "b")
	addComic(t, b, "Saga/Saga 002.cbz", "c")
	srv := scanned(t, a, b)
	fillRows(t, srv.Store)
	before := dumpRows(t, srv.Store)
	scanAgain(t, srv, a)
	wantGone(t, srv.Store, "saga")
	c := filepath.Join(t.TempDir(), "Comics-1")
	if err := os.Rename(b, c); err != nil {
		t.Fatal(err)
	}
	scanAgain(t, srv, a, c)
	wantDump(t, srv.Store, moved(before, b, c))
}

// Adding the folder above instead of the same one.
func TestFolderAddedAgainAsPartOfTheOneAboveKeepsEverything(t *testing.T) {
	a, top := t.TempDir(), t.TempDir()
	dc := filepath.Join(top, "DC")
	addComic(t, a, "Hulk/Hulk 001.cbz", "h")
	addComic(t, dc, "Batman/Batman 001.cbz", "a")
	srv := scanned(t, a, dc)
	fillRows(t, srv.Store)
	scanAgain(t, srv, a)
	scanAgain(t, srv, a, top)
	var title, match string
	id := store.PathToID("DC/Batman/Batman 001.cbz")
	srv.Store.DB().QueryRow(`SELECT title FROM issue_enrichment WHERE issue_id = ?`, id).Scan(&title)
	srv.Store.DB().QueryRow(`SELECT volume_id FROM series_match WHERE series_id = 'dc--batman'`).Scan(&match)
	if title == "" || match != "4batman" {
		t.Errorf("title %q, match %q", title, match)
	}
}

// --- A series folder renamed or moved in Finder.

func TestSeriesFolderRenamedKeepsEverything(t *testing.T) {
	b64 := func(p string) string { return store.PathToID(p) }
	for _, c := range []struct{ name, from, to, oldID, newID, oldName, newName string }{
		{"renamed", "Saga", "Saga (2012)", "saga", "saga-2012", "Saga", "Saga (2012)"},
		{"same id", "Saga (2012)", "Saga 2012", "saga-2012", "saga-2012", "Saga (2012)", "Saga 2012"},
		{"moved into a folder", "Saga", "Image/Saga", "saga", "image--saga", "Saga", "Saga"},
		{"moved out of one", "Image/Saga", "Saga", "image--saga", "saga", "Saga", "Saga"},
		{"publisher renamed", "Image/Saga", "Image Comics/Saga", "image--saga", "image-comics--saga", "Saga", "Saga"},
		{"other script", "Saga", "サーガ", "saga", store.SlugifyName("サーガ"), "Saga", "サーガ"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			addComic(t, root, "Other/Other 001.cbz", "z")
			addComic(t, root, c.from+"/001.cbz", "a")
			addComic(t, root, c.from+"/002.cbz", "b")
			srv := scanned(t, root)
			fillRows(t, srv.Store)
			before := dumpRows(t, srv.Store)
			os.WriteFile(filepath.Join(srv.CoverDir, "series_"+c.oldID+".jpg"), []byte("cover"), 0o644)
			move(t, root, c.from, c.to)

			for range 2 { // and it stays
				scanAgain(t, srv, root)
				// Check by content, so that ids inside the typed text don't matter.
				for q, want := range map[string]int{
					`SELECT COUNT(*) FROM series WHERE id = ?1 AND writer = 'typed ' || ?2 AND year = 1999 AND name = ?3`: 1,
					`SELECT COUNT(*) FROM series_match WHERE series_id = ?1 AND volume_id = '4' || ?2 AND ?3 <> ''`:       1,
					`SELECT COUNT(*) FROM series_enrichment WHERE series_id = ?1 AND instr(description, ?2) AND ?3 <> ''`: 1,
					`SELECT COUNT(*) FROM queue_series WHERE series_id = ?1 AND ?2 <> '' AND ?3 <> ''`:                    1,
					`SELECT COUNT(*) FROM collection_series WHERE series_id = ?1 AND ?2 <> '' AND ?3 <> ''`:               1,
					`SELECT COUNT(*) FROM reading_sessions WHERE series_id = ?1 AND ?2 <> '' AND ?3 <> ''`:                2,
				} {
					var n int
					if err := srv.Store.DB().QueryRow(q, c.newID, c.oldID, c.newName).Scan(&n); err != nil || n != want {
						t.Errorf("%d, %v, want %d: %s", n, err, want, q)
					}
				}
				for _, f := range []string{"/001.cbz", "/002.cbz"} {
					for _, q := range []string{
						`SELECT COUNT(*) FROM issues WHERE id = ?1 AND writer = 'w ' || ?2`,
						`SELECT COUNT(*) FROM issue_match WHERE issue_id = ?1 AND upstream_id = 'u' || ?2`,
						`SELECT COUNT(*) FROM issue_enrichment WHERE issue_id = ?1 AND title = 'T ' || ?2`,
						`SELECT COUNT(*) FROM reading_progress WHERE comic_id = ?1 AND current_page = 3 AND ?2 <> ''`,
						`SELECT COUNT(*) FROM bookmarks WHERE comic_id = ?1 AND note = 'here' AND ?2 <> ''`,
					} {
						var n int
						if err := srv.Store.DB().QueryRow(q, b64(c.to+f), b64(c.from+f)).Scan(&n); err != nil || n != 1 {
							t.Errorf("%s: %d, %v: %s", f, n, err, q)
						}
					}
				}
				if got := len(strings.Split(dumpRows(t, srv.Store), "\n")); got != len(strings.Split(before, "\n")) {
					t.Errorf("%d rows, want %d", got, len(strings.Split(before, "\n")))
				}
			}
			if _, err := os.Stat(filepath.Join(srv.CoverDir, "series_"+c.newID+".jpg")); err != nil {
				t.Errorf("cover: %v", err)
			}
			s, err := srv.Store.GetSeries(c.newID)
			if err != nil || s.CoverPath != c.to+"/001.cbz" || s.FolderPath != filepath.Join(root, c.to) {
				t.Errorf("series = %+v, %v", s, err)
			}
			if _, err := os.Stat(filepath.Join(root, s.CoverPath)); err != nil {
				t.Error(err)
			}
		})
	}
}

func volumeOf(t *testing.T, srv *Server, id string) string {
	t.Helper()
	var v string
	srv.Store.DB().QueryRow(`SELECT volume_id FROM series_match WHERE series_id = ?`, id).Scan(&v)
	return v
}

func titleOf(t *testing.T, srv *Server, path string) string {
	t.Helper()
	var v string
	srv.Store.DB().QueryRow(`SELECT title FROM issue_enrichment WHERE issue_id = ?`, store.PathToID(path)).Scan(&v)
	return v
}

func TestRenamedFolderWithVolumesInside(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Naruto/Volume 1/001.cbz", "a")
	addComic(t, root, "Naruto/Volume 2/001.cbz", "b") // the same name as in volume 1
	addComic(t, root, "Naruto/Naruto 003.cbz", "c")
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	move(t, root, "Naruto", "Manga/Naruto (1999)")
	scanAgain(t, srv, root)
	if v := volumeOf(t, srv, "manga--naruto-1999"); v != "4naruto" {
		t.Errorf("match = %q", v)
	}
	for _, f := range []string{"Volume 1/001.cbz", "Volume 2/001.cbz", "Naruto 003.cbz"} {
		if got := titleOf(t, srv, "Manga/Naruto (1999)/"+f); got != "T "+store.PathToID("Naruto/"+f) {
			t.Errorf("%s: title %q", f, got)
		}
	}
}

// "Batman" becomes "Batman (2011)", and "Batman New" becomes "Batman".
func TestFoldersThatTradeNames(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Batman/Batman 001.cbz", "old")
	addComic(t, root, "Batman/Batman 002.cbz", "old2")
	addComic(t, root, "Batman New/Batman 001.cbz", "new")
	addComic(t, root, "Batman New/Batman 002.cbz", "new2")
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	exec(t, srv, `UPDATE reading_progress SET current_page = 11 WHERE comic_id = ?`, store.PathToID("Batman New/Batman 001.cbz"))
	os.WriteFile(filepath.Join(srv.CoverDir, "series_batman.jpg"), []byte("old's cover"), 0o644)
	os.WriteFile(filepath.Join(srv.CoverDir, "series_batman-new.jpg"), []byte("new's cover"), 0o644)
	move(t, root, "Batman", "Batman (2011)")
	move(t, root, "Batman New", "Batman")
	scanAgain(t, srv, root)

	if a, b := volumeOf(t, srv, "batman-2011"), volumeOf(t, srv, "batman"); a != "4batman" || b != "4batman-new" {
		t.Errorf("matches = %q, %q", a, b)
	}
	if got := titleOf(t, srv, "Batman/Batman 002.cbz"); got != "T "+store.PathToID("Batman New/Batman 002.cbz") {
		t.Errorf("title = %q", got)
	}
	for path, page := range map[string]int{"Batman/Batman 001.cbz": 11, "Batman (2011)/Batman 001.cbz": 3} {
		if p, err := srv.Store.GetProgress(store.PathToID(path)); err != nil || p.CurrentPage != page {
			t.Errorf("%s: %+v, %v", path, p, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(srv.CoverDir, "series_batman.jpg")); string(b) != "new's cover" {
		t.Error("Batman has the old cover")
	}
	if b, _ := os.ReadFile(filepath.Join(srv.CoverDir, "series_batman-2011.jpg")); string(b) != "old's cover" {
		t.Error("Batman (2011) lost its cover")
	}
	wantGone(t, srv.Store, "batman-new")
}

// The old Batman was thrown away and another folder took its name.
func TestFolderRenamedOverADeletedOne(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Batman/Batman 001.cbz", "old")
	addComic(t, root, "Batman New/Batman 001.cbz", "new")
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	os.RemoveAll(filepath.Join(root, "Batman"))
	move(t, root, "Batman New", "Batman")
	scanAgain(t, srv, root)
	if v := volumeOf(t, srv, "batman"); v != "4batman-new" {
		t.Errorf("match = %q", v)
	}
	wantGone(t, srv.Store, "batman-new")
}

// A folder that only looks like the one that went is a new series.
func TestOtherComicsAreNotTakenForAMovedSeries(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Batman (2011)/Batman 001.cbz", "one book")
	addComic(t, root, "Batman (2011)/Batman 002.cbz", "one book 2")
	addComic(t, root, "One Shot/One Shot.cbz", "shot")
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	os.RemoveAll(filepath.Join(root, "Batman (2011)"))
	addComic(t, root, "Batman (2016)/Batman 001.cbz", "another")   // same names
	addComic(t, root, "Batman (2016)/Batman 002.cbz", "another 2") // other comics
	move(t, root, "One Shot/One Shot.cbz", "Best Of/One Shot.cbz") // one of many there
	os.Remove(filepath.Join(root, "One Shot"))
	addComic(t, root, "Best Of/A.cbz", "aa")
	addComic(t, root, "Best Of/B.cbz", "bb")
	scanAgain(t, srv, root)
	for _, id := range []string{"batman-2016", "best-of"} {
		if v := volumeOf(t, srv, id); v != "" {
			t.Errorf("%s took the match %q", id, v)
		}
	}
	wantGone(t, srv.Store, "batman-2011")
}

// A copy is a second series; the first keeps its things.
func TestCopiedFolderTakesNothing(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	before := dumpRows(t, srv.Store)
	addComic(t, root, "Saga copy/Saga 001.cbz", "a")
	scanAgain(t, srv, root)
	if v := volumeOf(t, srv, "saga-copy"); v != "" {
		t.Errorf("the copy took %q", v)
	}
	os.RemoveAll(filepath.Join(root, "Saga copy"))
	scanAgain(t, srv, root)
	wantDump(t, srv.Store, before)
}

// Moved while other changes came with it: a new issue, one file rewritten.
func TestRenamedFolderWithOtherChanges(t *testing.T) {
	root := t.TempDir()
	for i, n := range []string{"1", "2", "3", "4"} {
		addComic(t, root, "Saga/Saga 00"+n+".cbz", strings.Repeat("a", i+1))
	}
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	exec(t, srv, `UPDATE series SET name = 'My Saga'`)
	move(t, root, "Saga", "Saga (2012)")
	addComic(t, root, "Saga (2012)/Saga 005.cbz", "new")
	addComic(t, root, "Saga (2012)/Saga 004.cbz", "tagged since")
	scanAgain(t, srv, root)
	for _, n := range []string{"1", "2", "3", "4"} {
		if got := titleOf(t, srv, "Saga (2012)/Saga 00"+n+".cbz"); got != "T "+store.PathToID("Saga/Saga 00"+n+".cbz") {
			t.Errorf("issue %s: title %q", n, got)
		}
	}
	s, err := srv.Store.GetSeries("saga-2012")
	if err != nil || s.Name != "My Saga" || s.IssueCount != 5 {
		t.Errorf("series = %+v, %v", s, err)
	}
}

// Loose comics put into a folder of their own, and a series that was moved to
// the other comics folder.
func TestSeriesMovedElsewhereInTheLibrary(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	addComic(t, a, "Saga 001.cbz", "a")
	addComic(t, a, "Saga 002.cbz", "b")
	addComic(t, a, "Hulk/Hulk 001.cbz", "c")
	addComic(t, b, "Thor/Thor 001.cbz", "d")
	srv := scanned(t, a, b)
	fillRows(t, srv.Store)
	move(t, a, "Saga 001.cbz", "Saga/Saga 001.cbz")
	move(t, a, "Saga 002.cbz", "Saga/Saga 002.cbz")
	if err := os.Rename(filepath.Join(a, "Hulk"), filepath.Join(b, "The Hulk")); err != nil {
		t.Fatal(err)
	}
	scanAgain(t, srv, a, b)
	if v, w := volumeOf(t, srv, "saga"), volumeOf(t, srv, "the-hulk"); v != "4saga" || w != "4hulk" {
		t.Errorf("matches = %q, %q", v, w)
	}
	if got := titleOf(t, srv, "Saga/Saga 002.cbz"); got != "T "+store.PathToID("Saga 002.cbz") {
		t.Errorf("title %q", got)
	}
}

// Renamed while its drive is half readable: nothing can be told, so nothing moves.
func TestSeriesInAnUnreadableFolderIsNotMoved(t *testing.T) {
	srv, a, b := twoFolders(t)
	addComics(t, a, "Beta Two/Beta 001.cbz", "Beta Two/Beta 002.cbz") // the same files
	declareOffline(t, b)
	os.RemoveAll(b)
	scanAgain(t, srv, a, b)
	wantRows(t, srv.Store, "beta", 2)
}

// --- A start while the share is away.

func fakeInodes(t *testing.T) map[string]uint64 {
	t.Helper()
	inodes := map[string]uint64{}
	real := inodeOf
	inodeOf = func(p string) (uint64, bool) {
		if n, ok := inodes[p]; ok {
			return n, true
		}
		return 7, true
	}
	t.Cleanup(func() { inodeOf = real })
	return inodes
}

// restart forgets what the running server knew, and starts it on these folders.
func restart(srv *Server, roots ...string) {
	rootDevicesMu.Lock()
	clear(rootDevices)
	rootDevicesMu.Unlock()
	RecordRootDevices(srv.Store, roots)
}

func TestStartOnAnEmptyLeftoverFolderRemovesNothing(t *testing.T) {
	for _, state := range []string{"another folder", "the same folder, empty", "another folder with a stray file"} {
		t.Run(state, func(t *testing.T) {
			fakeDevices(t) // the leftover is on the same disk as ever
			inodes := fakeInodes(t)
			srv, a, b := twoFolders(t)
			addComics(t, b, "Delta/Delta 001.cbz", "Echo/Echo 001.cbz")
			scanAgain(t, srv, a, b)
			addUserRows(t, srv.Store)
			emptyDir(t, b)
			if state != "the same folder, empty" {
				inodes[b] = 99
			}
			if state == "another folder with a stray file" {
				addComics(t, b, "Beta/Beta 003.cbz")
			}
			restart(srv, a, b)
			for range 2 {
				scanAgain(t, srv, a, b)
				wantRows(t, srv.Store, "beta", 2)
				wantRows(t, srv.Store, "delta", 1)
				wantRows(t, srv.Store, "alpha", 1)
			}
			// The share is back.
			inodes[b] = 7
			emptyDir(t, b)
			addComics(t, b, "Beta/Beta 001.cbz", "Beta/Beta 002.cbz", "Delta/Delta 001.cbz")
			scanAgain(t, srv, a, b)
			wantRows(t, srv.Store, "beta", 2)
			wantGone(t, srv.Store, "echo") // deleted there meanwhile
		})
	}
}

// LCS was off while most of the library was put into other folders.
func TestStartAfterTidyingTheLibraryScansNormally(t *testing.T) {
	fakeDevices(t)
	fakeInodes(t)
	srv, a, b := twoFolders(t)
	os.RemoveAll(filepath.Join(a, "Gone"))
	move(t, a, "Alpha", "DC/Alpha")
	addComics(t, a, "New/New 001.cbz")
	restart(srv, a, b)
	scanAgain(t, srv, a, b)
	wantRows(t, srv.Store, "dc--alpha", 1)
	wantGone(t, srv.Store, "gone")
	if _, err := srv.Store.GetSeries("new"); err != nil {
		t.Error(err)
	}
}

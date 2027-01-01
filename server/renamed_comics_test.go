package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// wantIs checks that the comic at now has everything fillRows gave the one that
// was at was, in series.
func wantIs(t *testing.T, srv *Server, now, was, series string) {
	t.Helper()
	for _, q := range []string{
		`SELECT COUNT(*) FROM issues WHERE id = ?1 AND writer = 'w ' || ?2 AND number LIKE 'n%' AND format = 'hc' AND series_id = ?3`,
		`SELECT COUNT(*) FROM issue_match WHERE issue_id = ?1 AND upstream_id = 'u' || ?2 AND ?3 <> ''`,
		`SELECT COUNT(*) FROM issue_enrichment WHERE issue_id = ?1 AND title = 'T ' || ?2 AND ?3 <> ''`,
		`SELECT COUNT(*) FROM reading_progress WHERE comic_id = ?1 AND ?2 <> '' AND current_page = 3 AND total_pages = (SELECT size FROM issues WHERE id = ?1) AND ?3 <> ''`,
		`SELECT COUNT(*) FROM bookmarks WHERE comic_id = ?1 AND note = 'here ' || ?2 AND ?3 <> ''`,
		`SELECT COUNT(*) FROM reading_sessions WHERE comic_id = ?1 AND ?2 <> '' AND series_id = ?3`,
	} {
		var n int
		if err := srv.Store.DB().QueryRow(q, store.PathToID(now), store.PathToID(was), series).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s (was %s): %d, %v: %s", now, was, n, err, q)
		}
	}
	var stored string
	if srv.Store.DB().QueryRow(`SELECT filename FROM issues WHERE id = ?`, store.PathToID(now)).Scan(&stored); stored != filepath.Base(now) {
		t.Errorf("%s has the file name %q", now, stored)
	}
}

func countOf(t *testing.T, srv *Server, q string, args ...any) int {
	t.Helper()
	var n int
	if err := srv.Store.DB().QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

type filed struct{ from, to string }

func TestRenamedComicKeepsEverything(t *testing.T) {
	saga := []string{"Saga/Saga 001.cbz", "Saga/Saga 002.cbz", "Saga/Saga 003.cbz", "Saga/Saga 004.cbz"}
	for _, c := range []struct {
		name    string
		files   []string
		renames []filed
		series  string // that all of them are in after
	}{
		{"one", saga, []filed{{"Saga/Saga 002.cbz", "Saga/Saga #2 (2012).cbz"}}, "saga"},
		{"the first", saga, []filed{{"Saga/Saga 001.cbz", "Saga/Zero.cbz"}}, "saga"},
		{"capitals", saga, []filed{{"Saga/Saga 002.cbz", "Saga/SAGA 002.cbz"}}, "saga"},
		{"all", saga, []filed{{saga[0], "Saga/1.cbz"}, {saga[1], "Saga/2.cbz"}, {saga[2], "Saga/3.cbz"}, {saga[3], "Saga/4.cbz"}}, "saga"},
		{"two trade names", saga, []filed{{saga[0], "Saga/x"}, {saga[1], saga[0]}, {"Saga/x", saga[1]}}, "saga"},
		{"some move up a number", saga[:3], []filed{{saga[2], saga[3]}, {saga[1], saga[2]}}, "saga"},
		{"all move up a number", saga[:3], []filed{{saga[2], saga[3]}, {saga[1], saga[2]}, {saga[0], saga[1]}}, "saga"},
		{"the only one", []string{"One/One.cbz"}, []filed{{"One/One.cbz", "One/One (2010).cbz"}}, "one"},
		{"the folder too", saga, []filed{{saga[1], "Saga/Two.cbz"}, {"Saga", "Saga (2012)"}}, "saga-2012"},
		{"the folder and all", saga[:2], []filed{{saga[0], "Saga/1.cbz"}, {saga[1], "Saga/2.cbz"}, {"Saga", "Saga (2012)"}}, "saga-2012"},
		{"in a volume folder", []string{"Naruto/Volume 1/a.cbz", "Naruto/Volume 1/b.cbz", "Naruto/Volume 2/c.cbz"},
			[]filed{{"Naruto/Volume 1/b.cbz", "Naruto/Volume 1/Naruto 002.cbz"}}, "naruto"},
		{"to another volume folder", []string{"Naruto/Volume 1/a.cbz", "Naruto/Volume 1/b.cbz", "Naruto/Volume 2/c.cbz"},
			[]filed{{"Naruto/Volume 1/b.cbz", "Naruto/Volume 2/b.cbz"}}, "naruto"},
		{"loose", []string{"Saga 001.cbz", "Saga 002.cbz"}, []filed{{"Saga 002.cbz", "Saga 003.cbz"}}, "saga"},
		{"the only loose one", []string{"Sagga 001.cbz"}, []filed{{"Sagga 001.cbz", "Saga 001.cbz"}}, "saga"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			addComic(t, root, "Other/Other 001.cbz", "zz")
			at := map[string]string{} // old path -> new
			for i, f := range c.files {
				addComic(t, root, f, string(rune('a'+i)))
				at[f] = f
			}
			srv := scanned(t, root)
			fillRows(t, srv.Store)
			exec(t, srv, `UPDATE reading_progress SET total_pages = (SELECT size FROM issues WHERE id = comic_id)`)
			exec(t, srv, `UPDATE bookmarks SET note = 'here ' || comic_id`)
			for _, r := range c.renames {
				move(t, root, r.from, r.to)
				for was, now := range at {
					if now == r.from {
						at[was] = r.to
					} else if rel, ok := cutFolder(now, r.from); ok {
						at[was] = r.to + rel
					}
				}
			}
			for range 2 { // and it stays
				scanAgain(t, srv, root)
				for was, now := range at {
					wantIs(t, srv, now, was, c.series)
				}
				wantIs(t, srv, "Other/Other 001.cbz", "Other/Other 001.cbz", "other")
				if n := countOf(t, srv, `SELECT COUNT(*) FROM issues`); n != len(c.files)+1 {
					t.Errorf("%d issues", n)
				}
				if n := countOf(t, srv, `SELECT COUNT(*) FROM reading_progress`); n != len(c.files)+1 {
					t.Errorf("%d reading places", n)
				}
				// The series' own match is still there.
				if n := countOf(t, srv, `SELECT COUNT(*) FROM series_match WHERE series_id = ? AND volume_id LIKE '4%'`, c.series); n != 1 {
					t.Errorf("%s has no match", c.series)
				}
				// In the order of the names it has now, cover included.
				if n := countOf(t, srv, `SELECT COUNT(*) FROM series s JOIN issues i ON i.series_id = s.id AND i.position = 0
					WHERE s.id = ? AND s.cover_path LIKE '%' || i.filename AND s.issue_count = ?`, c.series, len(c.files)); n != 1 {
					t.Error("the cover or count is of the old names")
				}
			}
		})
	}
}

func cutFolder(path, folder string) (string, bool) {
	if len(path) > len(folder) && path[:len(folder)] == folder && path[len(folder)] == '/' {
		return path[len(folder):], true
	}
	return "", false
}

func TestComicMovedToAnotherSeries(t *testing.T) {
	for _, c := range []struct{ name, to, series string }{
		{"that is there", "Batman/Batman 001.cbz", "batman"},
		{"that is new", "Hulk/Hulk 001.cbz", "hulk"},
		{"loose", "Thor 001.cbz", "thor"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			addComic(t, root, "Mixed/Mixed 001.cbz", "a")
			addComic(t, root, "Mixed/Mixed 002.cbz", "b")
			addComic(t, root, "Batman/Batman 002.cbz", "c")
			srv := scanned(t, root)
			fillRows(t, srv.Store)
			exec(t, srv, `UPDATE reading_progress SET total_pages = (SELECT size FROM issues WHERE id = comic_id)`)
			exec(t, srv, `UPDATE bookmarks SET note = 'here ' || comic_id`)
			move(t, root, "Mixed/Mixed 002.cbz", c.to)
			for range 2 {
				scanAgain(t, srv, root)
				wantIs(t, srv, c.to, "Mixed/Mixed 002.cbz", c.series)
				wantIs(t, srv, "Mixed/Mixed 001.cbz", "Mixed/Mixed 001.cbz", "mixed")
				wantIs(t, srv, "Batman/Batman 002.cbz", "Batman/Batman 002.cbz", "batman")
				if n := countOf(t, srv, `SELECT SUM(issue_count) FROM series`); n != 3 {
					t.Errorf("%d issues counted", n)
				}
				// Only the comic moved: what the series is matched to didn't.
				if v := volumeOf(t, srv, c.series); c.series != "batman" && v != "" {
					t.Errorf("%s took the match %q", c.series, v)
				}
			}
		})
	}
}

// Another comic, or a copy, gets nothing.
func TestOtherComicsAreNotTakenForARenamedOne(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Saga 002.cbz", "b")
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	os.Remove(filepath.Join(root, "Saga/Saga 002.cbz"))
	addComic(t, root, "Saga/Saga 003.cbz", "another")
	b, _ := os.ReadFile(filepath.Join(root, "Saga/Saga 001.cbz"))
	os.WriteFile(filepath.Join(root, "Saga/Saga 001 copy.cbz"), b, 0o644)
	scanAgain(t, srv, root)
	if titleOf(t, srv, "Saga/Saga 001.cbz") == "" {
		t.Error("Saga 001 lost its title")
	}
	for _, f := range []string{"Saga/Saga 003.cbz", "Saga/Saga 001 copy.cbz"} {
		if got := titleOf(t, srv, f); got != "" {
			t.Errorf("%s took the title %q", f, got)
		}
	}
}

// The number came from the name, so it follows it. A typed one stays.
func TestRenamedComicGetsTheNumberOfItsNewName(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Saga 002.cbz", "b")
	addComic(t, root, "Saga/Saga 003.cbz", "c")
	srv := scanned(t, root)
	exec(t, srv, `UPDATE issues SET number = '3.5' WHERE filename = 'Saga 003.cbz'`)
	move(t, root, "Saga/Saga 002.cbz", "Saga/Saga 012.cbz")
	move(t, root, "Saga/Saga 003.cbz", "Saga/Saga 013.cbz")
	scanAgain(t, srv, root)
	for name, want := range map[string]string{"Saga 001.cbz": "1", "Saga 012.cbz": "12", "Saga 013.cbz": "3.5"} {
		if n := countOf(t, srv, `SELECT COUNT(*) FROM issues WHERE filename = ? AND number = ?`, name, want); n != 1 {
			t.Errorf("%s isn't number %s", name, want)
		}
	}
}

// A folder that couldn't be read says nothing about its comics.
func TestComicInAnUnreadableFolderIsNotRenamed(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Saga 002.cbz", "b")
	addComic(t, root, "Other/Other 001.cbz", "c")
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	before := dumpRows(t, srv.Store)
	b, _ := os.ReadFile(filepath.Join(root, "Saga/Saga 001.cbz"))
	os.WriteFile(filepath.Join(root, "Other/Saga 001.cbz"), b, 0o644) // a copy, made meanwhile
	orig := readComicDir
	readComicDir = func(dir string) ([]os.DirEntry, error) {
		if filepath.Base(dir) == "Saga" {
			return nil, os.ErrPermission
		}
		return orig(dir)
	}
	scanAgain(t, srv, root)
	readComicDir = orig
	os.Remove(filepath.Join(root, "Other/Saga 001.cbz"))
	scanAgain(t, srv, root)
	wantDump(t, srv.Store, before)
}

// A comic that was written into since the last scan is where it was. Another that
// comes at the same time, and is as large as it used to be, gets nothing of it. (A
// forced stop between the writing and its note: TestForcedStops, now and then.)
func TestAChangedComicIsNotANewOneOfItsOldSize(t *testing.T) {
	root := t.TempDir()
	addComic(t, root, "Saga/Saga 001.cbz", "a")
	addComic(t, root, "Saga/Saga 009.cbz", "i, as it was")
	srv := scanned(t, root)
	fillRows(t, srv.Store)
	old, err := os.Stat(filepath.Join(root, "Saga/Saga 001.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	was, err := os.ReadFile(filepath.Join(root, "Saga/Saga 001.cbz"))
	if err != nil {
		t.Fatal(err)
	}
	was[len(was)/2] ^= 1 // another comic
	addComic(t, root, "Saga/Saga 001.cbz", "a, and the details of it")
	second := filepath.Join(root, "Saga/Saga 002.cbz")
	if err := os.WriteFile(second, was, 0o644); err != nil {
		t.Fatal(err)
	}
	later := old.ModTime().Add(time.Minute)
	if err := os.Chtimes(second, later, later); err != nil {
		t.Fatal(err)
	}
	scanAgain(t, srv, root)
	if titleOf(t, srv, "Saga/Saga 001.cbz") == "" || countOf(t, srv, `SELECT COUNT(*) FROM reading_progress WHERE comic_id = ?`, store.PathToID("Saga/Saga 001.cbz")) != 1 {
		t.Error("Saga 001 lost what it had")
	}
	if got := titleOf(t, srv, "Saga/Saga 002.cbz"); got != "" {
		t.Errorf("Saga 002 took the title %q", got)
	}
}

// The same when it is the only comic of its series, which could have moved whole.
func TestAChangedComicAloneIsNotANewOneOfItsOldSize(t *testing.T) {
	for _, second := range []string{"Saga/Saga 002.cbz", "Monstress/Monstress 001.cbz"} {
		t.Run(second, func(t *testing.T) {
			root := t.TempDir()
			addComic(t, root, "Saga/Saga 001.cbz", "a")
			srv := scanned(t, root)
			fillRows(t, srv.Store)
			first, other := filepath.Join(root, "Saga/Saga 001.cbz"), filepath.Join(root, second)
			was, err := os.ReadFile(first)
			if err != nil {
				t.Fatal(err)
			}
			was[len(was)/2] ^= 1 // another comic
			addComic(t, root, "Saga/Saga 001.cbz", "a, and the details of it")
			if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(other, was, 0o644); err != nil {
				t.Fatal(err)
			}
			later := time.Now().Add(time.Minute)
			if err := os.Chtimes(other, later, later); err != nil {
				t.Fatal(err)
			}
			scanAgain(t, srv, root)
			if titleOf(t, srv, "Saga/Saga 001.cbz") == "" || countOf(t, srv, `SELECT COUNT(*) FROM reading_progress WHERE comic_id = ?`, store.PathToID("Saga/Saga 001.cbz")) != 1 {
				t.Error("Saga 001 lost what it had")
			}
			if got := titleOf(t, srv, second); got != "" {
				t.Errorf("%s took the title %q", second, got)
			}
		})
	}
}

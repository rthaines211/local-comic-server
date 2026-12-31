package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"

	"github.com/rthaines211/gutter-server/store"
)

// Accented names come in two forms that look the same: "é" as one character
// (NFC) and as "e" and an accent (NFD).

// newForm copies the comics in from to a folder of its own, with their names in
// form, as a disk does that stores them another way.
func newForm(t *testing.T, from string, form norm.Form) string {
	t.Helper()
	to := t.TempDir()
	inForm(t, from, to, form)
	return to
}

func inForm(t *testing.T, from, to string, form norm.Form) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == from {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		if d.IsDir() {
			return os.Mkdir(filepath.Join(to, form.String(rel)), 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, form.String(rel)), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

var accented = []string{
	"Astérix (1961)/Astérix 001.cbz", "Astérix (1961)/Astérix 002.cbz",
	"Éditions/Léo Loden/Léo Loden 01.cbz", // nested
	"Pokémon/Volume 1/Pokémon 001.cbz", "Pokémon/Volume 2/Pokémon 002.cbz",
	"Señor X/Señor X 001.cbz",
	"ドラえもん/ガ 1.cbz",
	"Saga/Saga 001.cbz", "Saga/Déjà Vu.cbz", // only the file
	"Élan 001.cbz", "Élan 002.cbz", // loose
}

// as is a dump with every name and id in the other form.
func as(dump, from, to string, form norm.Form) string {
	pairs := []string{from, to}
	for _, rel := range accented {
		rel = dual(form).String(rel)
		pairs = append(pairs, store.PathToID(rel), store.PathToID(form.String(rel)))
	}
	return sortLines(form.String(moved(dump, pairs...)))
}

func dual(form norm.Form) norm.Form {
	if form == norm.NFC {
		return norm.NFD
	}
	return norm.NFC
}

func TestDiskThatStoresAccentsAnotherWayKeepsEverything(t *testing.T) {
	for _, form := range []norm.Form{norm.NFD, norm.NFC} {
		for _, place := range []string{"same folder", "other folder"} {
			for _, sizes := range []string{"known", "not known"} { // as in a library from before they were noted
				t.Run([]string{"C", "D"}[form]+" "+place+" sizes "+sizes, func(t *testing.T) {
					made := t.TempDir()
					for _, rel := range accented {
						addComic(t, made, rel, rel)
					}
					old := newForm(t, made, dual(form))
					srv := scanned(t, old)
					fillRows(t, srv.Store)
					exec(t, srv, `UPDATE series SET name = 'My own name' WHERE id LIKE 'se%'`)
					if sizes == "not known" {
						exec(t, srv, `UPDATE issues SET size = 0, mtime = 0`)
					}
					exec(t, srv, `DELETE FROM issue_file_dates`) // read again from the copy
					for table, q := range map[string]string{"issues": "writer", "issue_match": "upstream_id", "issue_enrichment": "title"} {
						exec(t, srv, `UPDATE `+table+` SET `+q+` = 'x' || rowid`)
					}
					var stamps [2]int
					srv.Store.DB().QueryRow(`SELECT COUNT(*), SUM(size > 0) FROM issues`).Scan(&stamps[0], &stamps[1])
					if stamps[0] != len(accented) || (stamps[1] == 0) != (sizes == "not known") {
						t.Fatalf("comics and sizes: %v", stamps)
					}
					was := plainDump(t, srv)

					now := newForm(t, made, form)
					if place == "same folder" {
						gone := filepath.Join(t.TempDir(), "gone")
						if err := os.Rename(old, gone); err != nil {
							t.Fatal(err)
						}
						if err := os.Rename(now, old); err != nil {
							t.Fatal(err)
						}
						now = old
					}
					for range 2 {
						scanAgain(t, srv, now)
						got, want := looseNames(plainDump(t, srv)), looseNames(as(was, old, now, form))
						if got != want {
							t.Fatalf("got\n%s\n\nwant\n%s", got, want)
						}
					}
				})
			}
		}
	}
}

// A library from a version that made other ids of the two forms: they stay.
func TestIDsOfOlderVersionsStay(t *testing.T) {
	decomposed := norm.NFD.String("Astérix (1961)")
	const oldID, newID = "aste-rix-1961", "ast-rix-1961"
	build := func(t *testing.T) (*Server, string) {
		root := t.TempDir()
		addComic(t, root, decomposed+"/1.cbz", "a")
		srv := scanned(t, root)
		if id := seriesIDs(t, srv.Store)[0]; id != newID {
			t.Fatalf("id %q", id)
		}
		if err := srv.Store.MigrateSeriesFolder(newID, oldID, filepath.Join(root, decomposed), decomposed, nil); err != nil {
			t.Fatal(err)
		}
		fillRows(t, srv.Store)
		return srv, root
	}
	t.Run("same disk", func(t *testing.T) {
		srv, root := build(t)
		was := dumpRows(t, srv.Store)
		scanAgain(t, srv, root)
		wantDump(t, srv.Store, was)
	})
	t.Run("another disk, then again", func(t *testing.T) {
		srv, root := build(t)
		for _, form := range []norm.Form{norm.NFC, norm.NFD, norm.NFC} {
			root = newForm(t, root, form)
			scanAgain(t, srv, root)
			if ids := seriesIDs(t, srv.Store); len(ids) != 1 || ids[0] != oldID {
				t.Fatalf("ids %v", ids)
			}
			if n := countOf(t, srv, `SELECT COUNT(*) FROM reading_progress p JOIN issues i ON i.id = p.comic_id JOIN issue_match m ON m.issue_id = i.id
				JOIN series_match s ON s.series_id = i.series_id WHERE i.id = ? AND p.current_page = 3`,
				store.PathToID(form.String("Astérix (1961)/1.cbz"))); n != 1 {
				t.Fatal("the comic lost what it had")
			}
		}
	})
	// The folder was there twice, and listed as two series: both stay.
	t.Run("both forms", func(t *testing.T) {
		srv, root := build(t)
		composed := norm.NFC.String(decomposed)
		if _, err := os.Stat(filepath.Join(root, composed)); err == nil {
			t.Skip("this disk finds a name in either form")
		}
		addComic(t, root, composed+"/1.cbz", "b")
		if err := srv.Store.UpsertSeries(store.Series{ID: newID, Name: composed, FolderPath: filepath.Join(root, composed), IssueCount: 1, Publisher: "P"}); err != nil {
			t.Fatal(err)
		}
		if err := srv.Store.ReplaceIssues(newID, []store.Issue{{ID: store.PathToID(composed + "/1.cbz"), SeriesID: newID, Filename: "1.cbz", Number: "1"}}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			scanAgain(t, srv, root)
			for _, id := range []string{oldID, newID} {
				if n := countOf(t, srv, `SELECT COUNT(*) FROM issues WHERE series_id = ?`, id); n != 1 {
					t.Errorf("%s has %d comics", id, n)
				}
			}
		}
	})
}

// A new library: the same name in both forms is one comic, and one series.
func TestSameNameInBothFormsIsOneComic(t *testing.T) {
	made := t.TempDir()
	addComic(t, made, "Astérix/Astérix 001.cbz", "a")
	addComic(t, made, "Astérix/Astérix 002.cbz", "b")
	composed, decomposed := newForm(t, made, norm.NFC), newForm(t, made, norm.NFD)
	check := func(t *testing.T, roots ...string) {
		srv := scanned(t, roots...)
		for range 2 {
			if s, i := countOf(t, srv, `SELECT COUNT(*) FROM series`), countOf(t, srv, `SELECT COUNT(*) FROM issues`); s != 1 || i != 2 {
				t.Errorf("%d series, %d comics", s, i)
			}
			scanAgain(t, srv, roots...)
		}
	}
	t.Run("in two comics folders", func(t *testing.T) { check(t, composed, decomposed) })
	t.Run("in one folder", func(t *testing.T) {
		both := t.TempDir()
		inForm(t, made, both, norm.NFC)
		if _, err := os.Stat(filepath.Join(both, norm.NFD.String("Astérix"))); err == nil {
			t.Skip("this disk finds a name in either form")
		}
		inForm(t, made, both, norm.NFD)
		check(t, both)
	})
	t.Run("in one series folder", func(t *testing.T) {
		both := t.TempDir()
		if err := os.Mkdir(filepath.Join(both, "Asterix"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{composed, decomposed} {
			sub, _ := filepath.Glob(filepath.Join(dir, "*"))
			inForm(t, sub[0], filepath.Join(both, "Asterix"), map[string]norm.Form{composed: norm.NFC, decomposed: norm.NFD}[dir])
		}
		check(t, both)
	})
}

// plainDump is the dump without what differs between two copies of a library:
// file sizes and times, and what was read from the files again.
func plainDump(t *testing.T, srv *Server) string {
	t.Helper()
	var out []string
	for _, l := range strings.Split(dumpRows(t, srv.Store), "\n") {
		if !strings.HasPrefix(l, "issue_file_dates:") {
			out = append(out, stampRe.ReplaceAllString(l, ""))
		}
	}
	return strings.Join(out, "\n")
}

var stampRe = regexp.MustCompile(` (?:size|mtime)=\d+| created_at=time\.Date\([^)]*\)`)

// looseNames has a loose series' name in one form: its folder is made up, so it
// keeps the name it first got.
func looseNames(dump string) string {
	lines := strings.Split(dump, "\n")
	for i, l := range lines {
		if strings.Contains(l, "/.loose/") {
			lines[i] = norm.NFC.String(l)
		}
	}
	return sortLines(strings.Join(lines, "\n"))
}

package match

import (
	"context"
	"database/sql"
	"testing"

	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/store"
)

// fixtureDump makes a data file with the given SQL in it.
func fixtureDump(t *testing.T, rows string) *localcv.DB {
	t.Helper()
	path := t.TempDir() + "/localcv.db"
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
	CREATE TABLE cv_publisher (id INTEGER PRIMARY KEY, name TEXT, image_url TEXT, site_detail_url TEXT);
	CREATE TABLE cv_volume (id INTEGER PRIMARY KEY, name TEXT NOT NULL, aliases TEXT, start_year TEXT,
		publisher_id INTEGER, count_of_issues INTEGER, description TEXT, image_url TEXT, site_detail_url TEXT);
	CREATE TABLE cv_issue (id INTEGER PRIMARY KEY, volume_id INTEGER NOT NULL, name TEXT, issue_number TEXT,
		cover_date TEXT, store_date TEXT, description TEXT, image_url TEXT, site_detail_url TEXT,
		character_credits TEXT, person_credits TEXT, team_credits TEXT, location_credits TEXT,
		story_arc_credits TEXT, associated_images TEXT);
	CREATE TABLE comic_files (id INTEGER PRIMARY KEY, filename TEXT, file_size INTEGER, md5_hash TEXT,
		first_page_md5 TEXT, tth_hash TEXT, ct_phash TEXT, ct_ahash TEXT, cvid INTEGER);` + rows); err != nil {
		t.Fatal(err)
	}
	db.Close()
	cv, err := localcv.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cv.Close() })
	return cv
}

const supermen = `
	INSERT INTO cv_publisher(id, name) VALUES (1, 'DC Comics'), (2, 'Panini Verlag');
	INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues) VALUES
		(10, 'Absolute Superman', '2024', 1, 12), (20, 'Absolute Superman', '2025', 2, 4), (30, 'Nur Deutsch', '2025', 2, 4);
	INSERT INTO cv_issue(id, volume_id, name, issue_number, cover_date) VALUES
		(101, 10, 'One', '1', '2024-11-01'), (201, 20, 'Eins', '1', '2025-05-01'), (301, 30, 'Allein', '1', '2025-05-01');`

// Task 372: the folder's year is the German edition's, which began a year later.
func TestNameGuessSkipsEditionsInOtherLanguages(t *testing.T) {
	for _, c := range []struct{ folder, file, want string }{
		{"Absolute Superman (2025)", "Absolute Superman 001 (2025).cbz", "10"},
		{"Absolute Superman (2025) (German)", "Absolute Superman 001 (2025).cbz", "20"},
		{"Absolute Superman (2025)", "Absolute Superman 001 (Panini Verlag) (2025).cbz", "20"},
		{"Nur Deutsch (2025)", "Nur Deutsch 001 (2025).cbz", "30"}, // nothing else fits
		{"Absolute Superman (2026)", "Absolute Superman 001 (2026).cbz", "20"},
	} {
		st, _ := store.NewStore(t.TempDir() + "/app.db")
		lib := mkSeries(t, st, "s", c.folder, map[string]string{c.file: "1"})
		if m := runAndGet(t, st, fixtureDump(t, supermen), lib, "s"); m.VolumeID != c.want {
			t.Errorf("%s, %s: guessed %q, want %s", c.folder, c.file, m.VolumeID, c.want)
		}
		st.Close()
	}
}

// Task 360.
func TestSearchFindsTheSameWithAndWithoutThe(t *testing.T) {
	st, _ := store.NewStore(t.TempDir() + "/app.db")
	defer st.Close()
	r := NewRunner(st, fixtureDump(t, `
		INSERT INTO cv_volume(id, name, start_year) VALUES (1, 'The Walking Dead', '2003'), (2, 'Walking Dead', '2010'),
			(3, 'The Walking Dead Deluxe', '2020'), (4, 'Batman and the Outsiders', '1983'), (5, 'A Walk in Hell', '2014'), (6, 'The The', '1999');`),
		nil, func() int64 { return 1 })
	ids := func(q string) map[int64]bool {
		t.Helper()
		hits, err := r.SearchVolumes(q, 10, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := map[int64]bool{}
		for _, h := range hits {
			out[h.VolumeID] = true
		}
		return out
	}
	for _, q := range []string{"walking dead", "The Walking Dead", "the walking dead", "Walking Dead, The", "Walking Dead The"} {
		if got := ids(q); len(got) != 3 || !got[1] || !got[2] || !got[3] {
			t.Errorf("%q: %v", q, got)
		}
	}
	for q, want := range map[string]int64{"Batman and the Outsiders": 4, "A Walk in Hell": 5, "the": 6} {
		if got := ids(q); !got[want] {
			t.Errorf("%q: %v, want %d", q, got, want)
		}
	}
}

// Task 362: a comic without a number in its name, and someone typed 2.
func TestATypedNumberDecidesTheIssue(t *testing.T) {
	st, _ := store.NewStore(t.TempDir() + "/app.db")
	defer st.Close()
	lib := mkSeries(t, st, "saga", "Saga (2012)", map[string]string{"Saga 001 (2012).cbz": "1", "Saga - The Will.cbz": ""})
	two := "2"
	if err := st.UpdateIssueMetadata("saga-Saga - The Will.cbz", store.IssueMetadataPatch{Number: &two}); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, newCVFixture(t, "unused"), []string{lib}, func() int64 { return 1 })
	if _, err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Apply("saga"); err != nil {
		t.Fatal(err)
	}
	if e, err := st.GetIssueEnrichment("saga-Saga - The Will.cbz"); err != nil || e.Title != "Chapter Two" {
		t.Errorf("%+v, %v", e, err)
	}
}

// Task 371 with a matching data file.
func TestANewNumberBringsItsOwnDetails(t *testing.T) {
	for _, byHash := range []bool{false, true} {
		st, _ := store.NewStore(t.TempDir() + "/app.db")
		file := "Saga 001 (2012).cbz"
		lib := mkSeries(t, st, "saga", "Saga (2012)", map[string]string{file: "1"})
		sum := "unused"
		if byHash {
			sum = md5hex([]byte(file))
		}
		r := NewRunner(st, newCVFixture(t, sum), []string{lib}, func() int64 { return 1 })
		confirmSeries(t, st, "saga", store.SourceComicVine, "49019")
		if _, err := r.fillAndApply(context.Background(), mustGetSeries(t, st, "saga")); err != nil {
			t.Fatal(err)
		}
		id := "saga-" + file
		title := func(want string) {
			t.Helper()
			got := ""
			if e, err := st.GetIssueEnrichment(id); err == nil {
				got = e.Title
			}
			if got != want {
				t.Errorf("by hash %v: title %q, want %q", byHash, got, want)
			}
		}
		number := func(n string) {
			t.Helper()
			if err := st.UpdateIssueMetadata(id, store.IssueMetadataPatch{Number: &n}); err != nil {
				t.Fatal(err)
			}
			if ours, err := r.Renumbered(context.Background(), "saga", id); err != nil || !ours {
				t.Fatal(ours, err)
			}
		}
		title("Chapter One")
		number("2")
		title("Chapter Two")
		number("40") // not in the file
		title("")
		if err := r.RepinIssue(id, store.SourceComicVine, "317966"); err != nil { // by hand
			t.Fatal(err)
		}
		if err := r.Apply("saga"); err != nil {
			t.Fatal(err)
		}
		number("2")
		title("Chapter One")
		st.Close()
	}
}

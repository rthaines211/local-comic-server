package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// everything is what a library can hold about its comics: matches, typed details,
// places, bookmarks, lists. A new kind of row belongs here too.
var everything = []string{
	`UPDATE series SET writer = 'typed ' || id, publisher = 'P ' || id, year = 1999`,
	`UPDATE issues SET number = 'n' || position, writer = 'w ' || id`,
	`INSERT OR REPLACE INTO series_match (series_id, volume_id, state, confidence, candidates, confirmed_by) SELECT id, '4' || id, 'confirmed', 0.75, '[{"id":1}]', 'human' FROM series`,
	`INSERT OR REPLACE INTO series_enrichment (series_id, comicvine_volume_id, description, status, enriched_at, manual_fields) SELECT id, 9, 'typed', 'done', 5, '["description"]' FROM series`,
	`INSERT OR REPLACE INTO enrichment_state (series_id, status, chosen_volume_id) SELECT id, 'matched', 9 FROM series`,
	`INSERT OR REPLACE INTO series_genres (series_id, genre) SELECT id, 'G ' || id FROM series`,
	`INSERT OR REPLACE INTO issue_match (issue_id, upstream_id, state) SELECT id, 'u' || id, 'confirmed' FROM issues`,
	`INSERT OR REPLACE INTO issue_enrichment (issue_id, comicvine_issue_id, title, enriched_at, manual_fields) SELECT id, 3, 'T ' || id, 5, '["title"]' FROM issues`,
	`INSERT INTO reading_progress (comic_id, current_page, total_pages) SELECT id, 3, 20 FROM issues`,
	`INSERT INTO bookmarks (comic_id, page_num, note) SELECT id, 2, 'here' FROM issues`,
	`INSERT INTO chapters (comic_id, page_num, title) SELECT id, 1, 'Part one' FROM issues`,
	`INSERT INTO queues (id, name) VALUES ('q', 'Q')`,
	`INSERT INTO queue_series (queue_id, series_id, position) SELECT 'q', id, 1 FROM series`,
	`INSERT INTO collections (id, name) VALUES (1, 'C')`,
	`INSERT INTO collection_series (collection_id, series_id) SELECT 1, id FROM series`,
	`INSERT INTO reading_sessions (comic_id, series_id, started_at, ended_at) SELECT id, series_id, '2026-01-01', '2026-01-01' FROM issues`,
}

// holds is every row that everything wrote, with the times of a sync left out.
func holds(t *testing.T, dir string) (rows []string) {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "gutter.db")+"?_busy_timeout=10000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"series", "issues", "series_match", "series_enrichment", "enrichment_state", "series_genres",
		"issue_match", "issue_enrichment", "reading_progress", "bookmarks", "chapters", "queue_series", "collection_series", "reading_sessions"} {
		found, err := db.Query(`SELECT * FROM ` + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := found.Columns()
		for found.Next() {
			vals := make([]any, len(cols))
			for i := range vals {
				vals[i] = new(any)
			}
			if err := found.Scan(vals...); err != nil {
				t.Fatal(err)
			}
			line := table + ":"
			for i, c := range cols {
				if c != "updated_at" && c != "changed_at" {
					line += fmt.Sprintf(" %s=%v", c, *vals[i].(*any))
				}
			}
			rows = append(rows, line)
		}
		found.Close()
	}
	slices.Sort(rows)
	return rows
}

// A network drive drops off, a scan goes by without it, and macOS connects it
// again beside its old name: "Comics" is "Comics 1" now. Not one match, list or
// reading place may be lost, whether or not the Mac app saw it happen.
func TestADriveComesBackUnderAnotherName(t *testing.T) {
	for _, tc := range []struct {
		name string
		off  bool // LCS was closed meanwhile
		told bool // the app says where the folders went
		left bool // the old name is still there, an empty folder
	}{
		{"while LCS runs", false, true, false},
		{"while LCS runs, an empty folder left behind", false, true, true},
		{"while LCS runs, the app missed it", false, false, false},
		{"while LCS runs, missed, an empty folder left behind", false, false, true},
		{"while LCS was closed", true, true, false},
		{"while LCS was closed, an empty folder left behind", true, true, true},
		{"while LCS was closed, the app missed it", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top, dir := t.TempDir(), t.TempDir()
			mac, drive, back := filepath.Join(top, "Mac"), filepath.Join(top, "Volumes", "Comics"), filepath.Join(top, "Volumes", "Comics 1")
			folders := func(drive string) []string { // two of them are on the drive
				return []string{mac, filepath.Join(drive, "Library"), filepath.Join(drive, "Manga")}
			}
			for _, rel := range []string{"Mac/Bone/Bone 001.cbz", "Volumes/Comics/Library/Saga/Saga 001.cbz", "Volumes/Comics/Library/Saga/Saga 002.cbz",
				"Volumes/Comics/Library/Marvel/Thor/Thor 001.cbz", "Volumes/Comics/Library/Loose 001.cbz", "Volumes/Comics/Manga/Naruto/Volume 1/Naruto 001.cbz"} {
				comic(t, filepath.Join(top, rel), len(rel)*100)
			}
			s := startLiveIn(t, dir, "k", nil, folders(drive)...)
			type state struct {
				Scanning bool   `json:"is_scanning"`
				Pipeline bool   `json:"pipeline_running"`
				At       string `json:"last_scan_at"`
			}
			status := func() (st state) {
				_, body := s.get("/library/refresh/status")
				json.Unmarshal([]byte(body), &st)
				return st
			}
			at := "" // when the last scan was
			scanned := func(what string) {
				s.t.Helper()
				s.until(what, func() bool {
					st := status()
					if st.Scanning || st.Pipeline || strings.HasPrefix(st.At, "0001") || st.At == at {
						return false
					}
					at = st.At
					return true
				})
			}
			scan := func(what string) {
				s.t.Helper()
				at = status().At // a server that starts again writes the same time another way
				http.Post(s.base+"/library/refresh", "", nil)
				scanned(what)
			}
			stop := func() {
				p, _ := os.FindProcess(s.pid)
				p.Kill()
				s.until("it to stop", func() bool { code, _ := s.get("/library"); return code == 0 })
			}
			change := func(on, off []string, moved []map[string]string) {
				t.Helper()
				if code := s.use("k", map[string]any{"bookmarks": s.bookmarks(on), "offline": off, "moved": moved}); code != 204 {
					t.Fatalf("the folders %v: %d", on, code)
				}
				scanned("the scan after a change")
			}

			// A library that was used for a while.
			scanned("the first scan")
			stop()
			db, err := store.NewStore(filepath.Join(dir, "gutter.db"))
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range everything {
				if _, err := db.DB().Exec(q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			db.Close()
			s = startLiveIn(t, dir, "k", nil, folders(drive)...)
			scan("a scan")
			before := holds(t, dir)
			if n := len(before); n < 5*6+6*6 {
				t.Fatalf("only %d rows, so this tried nothing", n)
			}

			from, to := drive, back
			for range 2 { // the next day it has its first name again
				if err := os.Rename(from, from+" away"); err != nil {
					t.Fatal(err)
				}
				if tc.left {
					for _, f := range folders(from)[1:] {
						if err := os.MkdirAll(f, 0o755); err != nil {
							t.Fatal(err)
						}
					}
				}
				var moved []map[string]string
				env := map[string]string{}
				if tc.told {
					for i, f := range folders(from)[1:] {
						moved = append(moved, map[string]string{"from": f, "to": folders(to)[i+1]})
						env[f] = folders(to)[i+1]
					}
				}
				if tc.off {
					stop()
				} else {
					change([]string{mac}, folders(from)[1:], nil)
				}
				os.RemoveAll(to)
				if err := os.Rename(from+" away", to); err != nil {
					t.Fatal(err)
				}
				if tc.off {
					b, _ := json.Marshal(env)
					s = startLiveIn(t, dir, "k", []string{"LCS_MOVED=" + string(b)}, folders(to)...)
					scan("the scan after the start") // the app asks for one too
				} else {
					change(folders(to), nil, moved)
				}

				want := make([]string, len(before))
				for i, row := range before {
					want[i] = row
					if to != drive {
						want[i] = strings.ReplaceAll(row, drive+"/", to+"/")
					}
				}
				got := holds(t, dir)
				for _, row := range want {
					if !slices.Contains(got, row) {
						t.Errorf("as %q, lost:  %s", filepath.Base(to), row)
					}
				}
				for _, row := range got {
					if !slices.Contains(want, row) {
						t.Errorf("as %q, extra: %s", filepath.Base(to), row)
					}
				}
				for _, rel := range []string{"Saga/Saga 001.cbz", "Loose 001.cbz", "Naruto/Volume 1/Naruto 001.cbz", "Bone/Bone 001.cbz"} {
					if code, body := s.get(page(rel)); code != 200 {
						t.Errorf("as %q, a page of %s: %d %s", filepath.Base(to), rel, code, body)
					}
				}
				from, to = to, from
			}
		})
	}
}

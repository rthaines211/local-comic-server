package wholeserver

import (
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/match/gcd/gcdtest"
)

// Task 333: the Grand Comics Database's file is enough to match by name, year and number.
func TestMatchesWithTheGrandComicsDatabaseAlone(t *testing.T) {
	gcdFile := filepath.Join(t.TempDir(), "gcd.db")
	db, err := sql.Open("sqlite3", gcdFile)
	if err != nil {
		t.Fatal(err)
	}
	seed := gcdtest.Schema + `INSERT INTO gcd_publisher(id, name) VALUES (1,'Image'), (2,'DC'), (3,'Dark Horse');`
	for _, s := range []struct {
		id, publisher, year int
		name                string
	}{{500, 1, 2012, "Saga"}, {600, 2, 2016, "Batman"}, {601, 2, 1940, "Batman"}, {700, 3, 1994, "Hellboy"}} {
		seed += fmt.Sprintf(`INSERT INTO gcd_series(id,name,year_began,publisher_id,country_id,language_id,issue_count) VALUES (%d,'%s',%d,%d,225,25,3);`,
			s.id, s.name, s.year, s.publisher)
		for n := 1; n <= 3; n++ {
			id := s.id*10 + n
			seed += fmt.Sprintf(`INSERT INTO gcd_issue(id,series_id,number,title,key_date,sort_code) VALUES (%d,%d,'%d','%s part %d','%d-0%d-00',%d);
				INSERT INTO gcd_story(id,issue_id,type_id,sequence_number) VALUES (%d,%d,19,1);
				INSERT INTO gcd_story_credit(id,story_id,credit_type_id,creator_id) VALUES (%d,%d,1,1);`, id, s.id, n, s.name, n, s.year, n, n, id, id, id, id)
		}
	}
	if _, err := db.Exec(seed + `INSERT INTO gcd_creator_name_detail(id,name) VALUES (1,'A Writer');`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	comics := t.TempDir()
	for _, name := range []string{"Saga (2012)/Saga 001.cbz", "Saga (2012)/Saga 002.cbz", "Saga (2012)/Saga 003.cbz",
		"Batman (2016)/Batman 001.cbz", "Batman (2016)/Batman 002.cbz", "Nobody Knows (2001)/Nobody Knows 001.cbz"} {
		path := filepath.Join(comics, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, zipped(t, pages("001.jpg")...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := files(t, comics)

	// In its own setting, and as the one file that LCS's window lets someone choose.
	for _, setting := range []string{"gcd_db_path", "localcv_db_path"} {
		t.Run(setting, func(t *testing.T) {
			path, err := build()
			if err != nil {
				t.Fatal(err)
			}
			s := run(t, path, t.TempDir(), map[string]any{setting: gcdFile}, comics)
			s.scan(t, time.Minute)
			type guess struct {
				ID     string `json:"series_id"`
				Name   string `json:"name"`
				State  string `json:"state"`
				Source string `json:"guess_source"`
				Volume string `json:"guess_volume_id"`
			}
			want := map[string]string{
				"Saga (2012)":         "high_confidence gcd 500",
				"Batman (2016)":       "high_confidence gcd 600", // not the one of 1940
				"Nobody Knows (2001)": "no_match  ",
			}
			got, ids := map[string]string{}, map[string]string{}
			for until := time.Now().Add(20 * time.Second); time.Now().Before(until) && !maps.Equal(got, want); time.Sleep(100 * time.Millisecond) {
				var list struct{ Items []guess }
				s.get(t, "/review", &list)
				got = map[string]string{}
				for _, g := range list.Items {
					got[g.Name], ids[g.Name] = g.State+" "+g.Source+" "+g.Volume, g.ID
				}
			}
			if !maps.Equal(got, want) {
				t.Fatalf("the Inbox = %v, want %v", got, want)
			}
			s.must(t, "POST", "/review/"+ids["Saga (2012)"]+"/confirm", nil)
			titles := map[string]string{}
			for until := time.Now().Add(10 * time.Second); time.Now().Before(until) && len(titles) < 3; time.Sleep(100 * time.Millisecond) {
				var saga struct {
					Issues []struct{ Number, Title string } `json:"issues"`
				}
				s.get(t, "/library/"+ids["Saga (2012)"], &saga)
				for _, is := range saga.Issues {
					if is.Title != "" {
						titles[is.Number] = is.Title
					}
				}
			}
			if w := map[string]string{"1": "Saga part 1", "2": "Saga part 2", "3": "Saga part 3"}; !maps.Equal(titles, w) {
				t.Errorf("titles = %v, want %v", titles, w)
			}
		})
	}
	if !maps.Equal(before, files(t, comics)) {
		t.Error("matching changed a comic")
	}
}

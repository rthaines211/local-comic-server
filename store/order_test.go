package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/match/parse"
)

func TestSortIssues(t *testing.T) {
	for _, c := range []struct {
		name, folder string
		files        string // in the order wanted; "name=number" where a number was typed
	}{
		{"odd names", "Absolute Batman (2024)", "Absolute Batman 001 (2024).cbz, Absolute Batman 002 (2024).cbz, Absolute Batman 010.cbz, Absolute Batman #11.cbz, Absolute Batman 012.cbz, AbsBat-15.cbz, Absolute Batman 016 (2026).cbz"},
		{"typed number", "Saga", "Saga 001.cbz, wrong 9.cbz=2, Saga 003.cbz"},
		{"decimals and letters", "X", "X 0.cbz, X 1.cbz, X 1AU.cbz=1AU, X 001.5.cbz, X 2.cbz"},
		{"another title keeps to itself", "Batman", "Batman 001.cbz, Batman 002.cbz, Batman Eternal 001.cbz, Batman Eternal 002.cbz"},
		{"two runs by year", "Batman", "Batman (2011) 001.cbz, Batman (2011) 002.cbz, Batman (2016) 001.cbz, Batman (2016) 002.cbz"},
		{"trades and issues", "Saga", "Saga 001.cbz, Saga 002.cbz, Saga v01.cbz=1, Saga v02.cbz=2"},
		{"no number", "Saga", "Saga 001.cbz, Saga 002.cbz, Saga Special.cbz"},
		{"a reading order", "Civil War", "01 - Avengers 25.cbz=25, 02 - Thor 3.cbz=3, 03 - Avengers 26.cbz=26"},
		{"names after the number", "Tintin", "1 - America.cbz, 2 - Congo.cbz, 10 - Tibet.cbz"},
		{"title with a number", "100 Bullets", "100 Bullets 001.cbz, 100 Bullets #2.cbz, 100 Bullets 100.cbz"},
		{"only numbers", "52", "1.cbz, 02.cbz, #3.cbz, 52.cbz"},
	} {
		want := strings.Split(c.files, ", ")
		issues := make([]Issue, len(want))
		for i, f := range want {
			name, typed, ok := strings.Cut(f, "=")
			want[i] = name
			issues[i] = Issue{ID: PathToID(c.folder + "/" + name), Filename: name, Number: typed}
			title := c.folder
			if c.name == "only numbers" {
				title = ""
			}
			if !ok {
				issues[i].Number, _ = parse.IssueNumber(name, title)
			}
		}
		for range len(want) { // from any order
			issues = append(issues[1:], issues[0])
			SortIssues("/lib/"+c.folder, issues)
			var got []string
			for _, i := range issues {
				got = append(got, i.Filename)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s:\n got %q\nwant %q", c.name, got, want)
				break
			}
		}
	}
}

// Numbers start again in each volume folder, also below another folder.
func TestSortIssuesKeepsVolumes(t *testing.T) {
	var issues []Issue
	var want []string
	for _, p := range []string{"Manga/Naruto/Volume 1/a 2.cbz", "Manga/Naruto/Volume 1/a #1.cbz", "Manga/Naruto/Volume 2/a 1.cbz", "Manga/Naruto/Volume 2/a 2.cbz"} {
		n, _ := parse.IssueNumber(filepath.Base(p), "")
		issues = append(issues, Issue{ID: PathToID(p), Filename: filepath.Base(p), Number: n})
		want = append(want, issues[len(issues)-1].ID)
	}
	want[0], want[1] = want[1], want[0]
	SortIssues("/lib/Manga/Naruto", issues)
	for i, iss := range issues {
		if iss.ID != want[i] {
			t.Errorf("%d: %s", i, iss.Filename)
		}
	}
}

// A library from before: the order and the numbers that were too hard come
// right at the start, without a scan, and once.
func TestOldLibraryIsRenumbered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gutter.db")
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO series (id, name, folder_path, updated_at) VALUES ('b', '100 Bullets', '/lib/100 Bullets', '2020-01-01')`)
	for i, f := range []string{"100 Bullets #11.cbz", "100 Bullets 001.cbz", "100 Bullets 002.cbz", "Specials/100 Bullets SP 3.cbz"} {
		n := ""
		if i == 0 {
			n = "11"
		} else if i == 2 {
			n = "typed"
		}
		exec(`INSERT INTO issues (id, series_id, filename, number, position) VALUES (?, 'b', ?, ?, ?)`, PathToID("100 Bullets/"+f), filepath.Base(f), n, i)
	}
	exec(`DROP TABLE issues_in_order`)
	list := func() (out []string) {
		issues, err := s.ListIssues("b")
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range issues {
			out = append(out, i.Filename+"="+i.Number)
		}
		return out
	}
	reopen := func() {
		s.Close()
		if s, err = NewStore(path); err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	defer func() { s.Close() }()
	// In a series with folders inside it, each folder keeps its place.
	want := []string{"100 Bullets 001.cbz=1", "100 Bullets #11.cbz=11", "100 Bullets 002.cbz=typed", "100 Bullets SP 3.cbz="}
	if got := list(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	var updated string
	if s.db.QueryRow(`SELECT updated_at FROM series`).Scan(&updated); strings.HasPrefix(updated, "2020") {
		t.Error("devices aren't told")
	}
	empty := ""
	if err := s.UpdateIssueMetadata(PathToID("100 Bullets/100 Bullets 001.cbz"), IssueMetadataPatch{Number: &empty}); err != nil {
		t.Fatal(err)
	}
	reopen()
	if got := list(); !slices.Contains(got, "100 Bullets 001.cbz=") {
		t.Errorf("a number taken out by hand came back: %q", got)
	}
}

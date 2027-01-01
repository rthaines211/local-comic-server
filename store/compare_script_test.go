package store

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Task 69: two copies of a library, and what became of each series.
func TestCompareLibrariesScript(t *testing.T) {
	for _, tool := range []string{"sh", "sqlite3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs " + tool)
		}
	}
	dir := t.TempDir()
	library := func(file string, series map[string][]string, more string) string {
		path := filepath.Join(dir, file)
		s, err := NewStore(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		for name, comics := range series {
			id := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
			if _, err := s.db.Exec(`INSERT INTO series (id, name, folder_path, issue_count) VALUES (?,?,?,?)`, id, name, "/comics/"+name, len(comics)); err != nil {
				t.Fatal(err)
			}
			for _, c := range comics {
				if _, err := s.db.Exec(`INSERT INTO issues (id, series_id, filename) VALUES (?,?,?)`, c, id, c+".cbz"); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := s.db.Exec(more); err != nil {
			t.Fatal(err)
		}
		return path
	}
	before := library("before.db", map[string][]string{
		"Saga": {"s1", "s2"}, "Saga Extras": {"x1"}, "It's Gone": {"g1", "g2"}, "Halved": {"h1", "h2"},
		"Batman": {"b1"}, "Batman Annual": {"a1"}, "Hellboy": {"e1", "e2"},
	}, "")
	after := library("after.db", map[string][]string{
		"Saga": {"s1", "s2", "x1", "h1"}, "Batman": {"b1"}, "Batman Annual": {"a1"}, "Hellboy": {"e1"}, "New One": {"n1"},
	}, `INSERT INTO series_annuals (annual_id, parent_id) VALUES ('batman-annual', 'batman')`)
	look := func() string {
		var all strings.Builder
		for _, e := range must(os.ReadDir(dir)) {
			all.WriteString(e.Name() + string(must(os.ReadFile(filepath.Join(dir, e.Name())))))
		}
		return all.String()
	}
	was := look()
	run := func(a, b string) (string, int) {
		out, err := exec.Command("sh", filepath.Join("..", "scripts", "compare-libraries.sh"), a, b).CombinedOutput()
		var code *exec.ExitError
		if err != nil && !errors.As(err, &code) {
			t.Fatal(err)
		}
		if code == nil {
			return string(out), 0
		}
		return string(out), code.ExitCode()
	}
	out, code := run(before, after)
	want := `Before: 7 series, 11 comics
After:  5 series, 8 comics

Only in the library before
  missing    It's Gone: 2 comics, /comics/It's Gone
  in part    Halved: 1 of 2 in Saga, the others are gone
  joined     Saga Extras: all 1 in Saga

Only in the library after
  new        New One: 1 comic, /comics/New One

In both, and shown inside another series now
  tucked in  Batman Annual: in Batman

In both, with comics that are gone
  Hellboy: 1
`
	if out != want || code != 1 {
		t.Errorf("exit %d:\n%s\nwant 1:\n%s", code, out, want)
	}
	if out, code := run(before, before); code != 0 || strings.Count(out, "  none") != 4 {
		t.Errorf("the same library: exit %d\n%s", code, out)
	}
	if out, code := run(before, filepath.Join(dir, "nothing.db")); code != 2 {
		t.Errorf("no file: exit %d %s", code, out)
	}
	if look() != was {
		t.Error("a library changed, or a file came beside it")
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

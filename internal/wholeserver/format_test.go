package wholeserver

import (
	"cmp"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// TestLibraryFormatIsRaised compares a library of the newest released version
// with what this one makes of it. When there is something new in it, an older
// LCS must not open it, so libraryFormat (store/format.go) has to be higher than
// what that release wrote.
func TestLibraryFormatIsRaised(t *testing.T) {
	made, _ := filepath.Glob(oldLibraries + "/*.db.gz")
	newest := slices.MaxFunc(made, func(a, b string) int { return cmp.Compare(versionNumber(a), versionNumber(b)) })
	version := strings.TrimSuffix(filepath.Base(newest), ".db.gz")
	_, _, data, _ := unpack(t, version, t.TempDir())
	path := filepath.Join(data, "gutter.db")
	was, before := whatItHolds(t, path)
	s, err := store.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	is, after := whatItHolds(t, path)
	var added []string
	for what := range after {
		if !before[what] {
			added = append(added, what)
		}
	}
	slices.Sort(added)
	if len(added) > 0 && is <= was {
		t.Errorf("a library has these since LCS %s:\n  %s\nRaise libraryFormat in store/format.go to %d.", version, strings.Join(added, "\n  "), was+1)
	}
}

func versionNumber(file string) (n int) {
	var a, b, c int
	fmt.Sscanf(filepath.Base(file), "%d.%d.%d", &a, &b, &c)
	return a*1_000_000 + b*1000 + c
}

// whatItHolds is a library's format, and its columns and what was done to it once.
func whatItHolds(t *testing.T, path string) (format int, holds map[string]bool) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&format); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT 'column ' || m.name || '.' || c.name FROM sqlite_master m, pragma_table_info(m.name) c WHERE m.type = 'table'
		UNION SELECT 'migration ' || name FROM migrations`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	holds = map[string]bool{}
	for rows.Next() {
		var what string
		rows.Scan(&what)
		holds[what] = true
	}
	return format, holds
}

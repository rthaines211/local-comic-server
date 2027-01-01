package wholeserver

import (
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// A comic read privately leaves nothing that says it was read. SpinRack then
// asks for the pages and sends no place; LCS can't tell that from any other
// device that looks at a comic, so the same goes for all of them. What is left is
// listed here and in docs/CONFIG.md.
func TestPrivateReadingLeavesNoTrace(t *testing.T) {
	comics, data := t.TempDir(), t.TempDir()
	for _, name := range []string{"Secret 001", "Secret 002", "Open 001"} {
		dir := filepath.Join(comics, strings.Fields(name)[0])
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, name+".cbz"), zipped(t, three()...), 0o644)
	}
	s := start(t, data, comics)
	s.scan(t, time.Minute)
	var secret issue
	for _, is := range s.library(t) {
		if is.Name == "Secret 001.cbz" || strings.Contains(is.Name, "Secret 001") {
			secret = is
		}
	}
	if secret.ID == "" {
		t.Fatal("the comic isn't listed")
	}
	time.Sleep(time.Second) // what follows a scan
	tables, answers, said := dumpTables(t, data), readAnswers(t, s), len(s.log.Bytes())

	id := url.PathEscape(secret.ID)
	for _, path := range []string{"/library/" + url.PathEscape(secret.SeriesID), "/library/" + url.PathEscape(secret.SeriesID) + "/cover",
		"/comics/" + id + "/cover", "/comics/" + id + "/info", "/comics/" + id + "/manifest", "/comics/" + id + "/pages/0", "/comics/" + id + "/pages/1",
		"/comics/" + id + "/pages/1/thumbnail", "/comics/" + id + "/pages/2", "/comics/" + id + "/pages/9", "/comics/" + id + "/download"} {
		req, _ := http.NewRequest("GET", s.url+path, nil)
		req.Header.Set("X-Device-ID", "ipad")
		req.Header.Set("X-Device-Name", "iPad")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != 200 && !strings.HasSuffix(path, "/9") {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
	time.Sleep(time.Second)

	log := string(s.log.Bytes()[said:])
	if !strings.Contains(log, "/comics/{id}/pages/1 ") {
		t.Errorf("the pages aren't in the log at all: %s", log)
	}
	times := func(text string) (n int) {
		for _, name := range []string{secret.ID, secret.SeriesID, "Secret"} {
			n += strings.Count(text, name)
		}
		return n
	}
	mentions := func(text string) bool { return times(text) > 0 }
	if mentions(log) {
		t.Errorf("the log says which comic:\n%s", log)
	}
	for path, now := range readAnswers(t, s) {
		// Listed as new, say, is no trace: that was so before.
		if times(now) != times(answers[path]) {
			t.Errorf("GET %s says more or less of it now:\n%s\nbefore:\n%s", path, now, answers[path])
		}
	}
	for table, now := range dumpTables(t, data) {
		for _, row := range now {
			if !slices.Contains(tables[table], row) && mentions(row) {
				t.Errorf("the library has a new row in %s: %s", table, row)
			}
		}
	}
	// The picture of a page it was asked for has no name on it, but it is there.
	filepath.WalkDir(data, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.Contains(d.Name(), "gutter.db") || filepath.Base(filepath.Dir(path)) == "covers" {
			return err
		}
		b, err := os.ReadFile(path)
		if err == nil && (mentions(path) || mentions(string(b))) {
			t.Errorf("%s names the comic", path)
		}
		return nil
	})
}

// readAnswers is all that tells of reading: to SpinRack, LCS's window, the
// console and Claude.
func readAnswers(t *testing.T, s *server) map[string]string {
	out := map[string]string{}
	for _, path := range []string{"/reading", "/now", "/stats/summary", "/stats/history", "/stats/year", "/devices/seen",
		"/admin/logs", "/sync?since=0", "/opds/reading", "/opds/next-up", "/integration/file-state?path=x", "/_admin/logs", "/library/refresh/status"} {
		_, _, body := s.ask(t, path)
		out[path] = string(body)
	}
	return out
}

func dumpTables(t *testing.T, data string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(data, "gutter.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	names, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for names.Next() {
		var n string
		names.Scan(&n)
		tables = append(tables, n)
	}
	names.Close()
	out := map[string][]string{}
	for _, table := range tables {
		rows, err := db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			continue // a search index of SQLite's own
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			to := make([]any, len(cols))
			for i := range vals {
				to[i] = &vals[i]
			}
			rows.Scan(to...)
			for i, v := range vals {
				if b, ok := v.([]byte); ok {
					vals[i] = string(b)
				}
			}
			out[table] = append(out[table], fmt.Sprint(vals...))
		}
		rows.Close()
	}
	return out
}

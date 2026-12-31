package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func askTwice(t *testing.T, srv *Server, method string) (out TwiceReport) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(rec, httptest.NewRequest(method, "/library/duplicates", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code >= 300 {
		t.Fatalf("%s: %d %s", method, rec.Code, rec.Body)
	}
	return out
}

// twice looks for them and tells what it found, one group to a line.
func twice(t *testing.T, srv *Server, roots ...string) (TwiceReport, string) {
	t.Helper()
	askTwice(t, srv, "POST")
	var r TwiceReport
	for range 500 {
		if r = askTwice(t, srv, "GET"); r.State != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r.State != "done" {
		t.Fatalf("state %+v", r)
	}
	var lines []string
	for _, g := range r.Groups {
		var names []string
		for _, f := range g.Files {
			name := f.Path
			for i, root := range roots {
				if rel, err := filepath.Rel(root, f.Path); err == nil && filepath.IsLocal(rel) {
					name = fmt.Sprintf("%d:%s", i+1, rel)
				}
			}
			if !f.Listed {
				name = "(" + name + ")"
			}
			names = append(names, name)
		}
		slices.Sort(names)
		lines = append(lines, g.Kind+" "+strings.Join(names, ", "))
	}
	slices.Sort(lines)
	return r, strings.Join(lines, "\n")
}

func TestComicsOwnedTwice(t *testing.T) {
	srv, one := coverServer(t)
	two := t.TempDir()
	srv.ComicDirs = []string{one, two}
	page := func(n int) []byte { return []byte(fmt.Sprintf("page %03d", n)) }
	comic := func(root, rel string, from int, info string) string {
		t.Helper()
		path := filepath.Join(root, rel)
		writeZipOf(t, path, "1.jpg", page(from), "2.jpg", page(from+1), "ComicInfo.xml", []byte(info))
		return path
	}
	copyTo := func(from, root, rel string) {
		t.Helper()
		b, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755)
		if err := os.WriteFile(filepath.Join(root, rel), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	saga1 := comic(one, "Saga/Saga 001.cbz", 10, "<ComicInfo/>")
	copyTo(saga1, two, "Downloads/Some comic.cbz") // whatever it is called
	copyTo(saga1, one, "Saga/Saga 001 copy.cbz")   // not listed
	comic(one, "Saga/Saga 002.cbz", 20, "<ComicInfo/>")
	comic(one, "Saga/Saga 003.cbz", 30, "<ComicInfo/>") // as large as 002
	comic(two, "Reading now/Saga 002 (2012) (Digital).cbz", 20, "<ComicInfo><Title>Other</Title></ComicInfo>")
	comic(two, "Other/Saga 003.cbz", 90, "<ComicInfo/>") // the same name, another comic
	if err := os.Link(filepath.Join(one, "Saga/Saga 003.cbz"), filepath.Join(one, "Saga/Linked 9.cbz")); err != nil {
		t.Fatal(err)
	}
	comic(one, "Thor/Thor 001.cbz", 40, "<ComicInfo/>")
	comic(two, "Marvel/The Mighty 1.cbz", 60, "<ComicInfo/>")
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"Thor/Thor 001.cbz", "Marvel/The Mighty 1.cbz"} {
		mustExec(t, srv.Store, `INSERT INTO issue_match (issue_id, upstream_id, state) VALUES ('`+pathToID(id)+`', '77', '`+store.MatchStateConfirmed+`')`)
	}
	// Guesses and books of several issues say nothing.
	mustExec(t, srv.Store,
		`INSERT INTO issue_match (issue_id, upstream_id, state) VALUES ('`+pathToID("Saga/Saga 003.cbz")+`', '5', 'low_confidence'), ('`+pathToID("Other/Saga 003.cbz")+`', '5', 'confirmed')`)

	if r := askTwice(t, srv, "GET"); r.State != "never" || r.Groups == nil {
		t.Errorf("before: %+v", r)
	}
	before := filesOf(t, one) + filesOf(t, two)
	r, got := twice(t, srv, one, two)
	want := strings.Join([]string{
		"exact (1:Saga/Saga 001 copy.cbz), 1:Saga/Saga 001.cbz, 2:Downloads/Some comic.cbz",
		"same_issue 1:Thor/Thor 001.cbz, 2:Marvel/The Mighty 1.cbz",
		"same_pages 1:Saga/Saga 002.cbz, 2:Reading now/Saga 002 (2012) (Digital).cbz",
	}, "\n")
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	fi, _ := os.Stat(saga1)
	if g := r.Groups[0]; g.Kind != twiceExact || g.Extra != 2*fi.Size() || g.Files[0].Series != "Saga" || r.Extra <= g.Extra || r.Unread != 0 || r.Compared != r.Total {
		t.Errorf("report: %+v", r)
	}
	if after := filesOf(t, one) + filesOf(t, two); after != before {
		t.Errorf("files changed:\n%s\n%s", before, after)
	}

	// A folder that is away is named, and the rest is still looked at.
	os.RemoveAll(filepath.Join(two, "Marvel"))
	if r, got := twice(t, srv, one, two); strings.Contains(got, "Thor") || !strings.Contains(got, "exact") || len(r.Skipped) != 1 {
		t.Errorf("after one went: %v\n%s", r.Skipped, got)
	}
}

func filesOf(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	filepath.Walk(root, func(path string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			fmt.Fprintln(&b, path, fi.Size(), fi.ModTime().UnixNano())
		}
		return err
	})
	return b.String()
}

func TestLookingForTwiceStops(t *testing.T) {
	srv, root := coverServer(t)
	writeZipOf(t, filepath.Join(root, "Saga", "Saga 001.cbz"), "1.jpg", []byte("x"))
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, nil); err != nil {
		t.Fatal(err)
	}
	srv.lastPageServed.Store(time.Now().UnixNano()) // someone reads, so it waits
	if r := askTwice(t, srv, "POST"); r.State != "running" {
		t.Errorf("%+v", r)
	}
	if r := askTwice(t, srv, "DELETE"); r.State != "stopped" {
		t.Errorf("%+v", r)
	}
}

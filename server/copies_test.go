package server

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCopyOf(t *testing.T) {
	for name, want := range map[string]string{
		"Saga 001 copy.cbz": "Saga 001.cbz", "Saga 001 copy 2.cbz": "Saga 001.cbz", "Saga 001 (1).cbz": "Saga 001.cbz", "Saga 001 2.cbz": "Saga 001.cbz",
		"Saga 001 - Copy.cbz": "Saga 001.cbz", "Saga 001 - Copy (2).cbz": "Saga 001.cbz", "Saga 001 Kopie.cbz": "Saga 001.cbz", "Saga 001 copy copy.cbz": "Saga 001 copy.cbz",
		"Saga 001のコピー.cbz": "Saga 001.cbz",
		"Saga 001.cbz":     "", "Saga 001 (2012).cbz": "", "Copy.cbz": "", "Photocopy.cbz": "", "2.cbz": "",
	} {
		if got := copyOf(name); got != want {
			t.Errorf("copyOf(%q) = %q, want %q", name, got, want)
		}
	}
}

func duplicate(t *testing.T, root, from, to string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, from))
	if err == nil {
		err = os.WriteFile(filepath.Join(root, to), b, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func listed(t *testing.T, srv *Server, series string) string {
	t.Helper()
	issues, err := srv.Store.ListIssues(series)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range issues {
		out = append(out, strings.TrimSuffix(i.Filename, filepath.Ext(i.Filename)))
	}
	return strings.Join(out, ", ")
}

func TestExactCopiesAreListedOnce(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	info(t, root, "Saga/Saga 001.cbz", "<Title>One</Title>")
	info(t, root, "Saga/Saga 002.cbz", "<Title>Two</Title>")
	for _, c := range []string{"copy", "copy 2", "(1)", "2", "copy copy"} {
		duplicate(t, root, "Saga/Saga 001.cbz", "Saga/Saga 001 "+c+".cbz")
	}
	info(t, root, "Saga/Saga 002 copy.cbz", "<Title>Not</Title>")     // the same size
	duplicate(t, root, "Saga/Saga 001.cbz", "Saga/Saga 003 copy.cbz") // of nothing here
	snap := mustScan(t, srv, root)
	if got := listed(t, srv, "saga"); got != "Saga 001, Saga 002 copy, Saga 002, Saga 003 copy" {
		t.Errorf("listed: %s", got)
	}
	said := 0
	for _, l := range snap.LogEntries {
		if strings.Contains(l.Message, "is a copy of") {
			said++
		}
	}
	if said != 5 {
		t.Errorf("%d copies in the log: %+v", said, snap.LogEntries)
	}
	for _, c := range []string{"copy", "copy copy"} {
		var why notListed
		call(t, srv, "GET", "/library/why?path="+url.QueryEscape(filepath.Join(root, "Saga", "Saga 001 "+c+".cbz")), "", &why)
		if why.Code != whyExactCopy || filepath.Base(why.Instead) != "Saga 001.cbz" {
			t.Errorf("why: %+v", why)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "Saga/Saga 001 copy.cbz")); err != nil {
		t.Error(err)
	}
}

// info20 is info with the 20 pages the reading places here are of.
func info20(t *testing.T, root, rel, details string) {
	t.Helper()
	files := []any{"ComicInfo.xml", []byte("<ComicInfo>" + details + "</ComicInfo>")}
	for i := range 20 {
		files = append(files, fmt.Sprintf("%02d.jpg", i), []byte("not a picture"))
	}
	writeZipOf(t, filepath.Join(root, rel), files...)
}

// A copy that was listed before: what it had goes to the comic.
func TestAListedCopyHandsOver(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	st := srv.Store
	info20(t, root, "Saga/Saga 001.cbz", "<Title>One</Title>")
	info20(t, root, "Saga/Saga 001 copy.cbz", "<Title>Other</Title>")
	info20(t, root, "Saga/Saga 002.cbz", "<Title>Two</Title>")
	info20(t, root, "Saga/Saga 002 copy.cbz", "<Title>Odd</Title>")
	mustScan(t, srv, root)
	one, copied := pathToID("Saga/Saga 001.cbz"), pathToID("Saga/Saga 001 copy.cbz")
	two, copied2 := pathToID("Saga/Saga 002.cbz"), pathToID("Saga/Saga 002 copy.cbz")
	mustExec(t, st,
		`INSERT INTO reading_progress (comic_id, current_page, total_pages) VALUES ('`+one+`', 3, 20), ('`+copied+`', 9, 20)`,
		`INSERT INTO bookmarks (comic_id, page_num) VALUES ('`+one+`', 1), ('`+copied+`', 7)`,
		`INSERT INTO issue_enrichment (issue_id, comicvine_issue_id, enriched_at, title, manual_fields) VALUES
			('`+two+`', 0, 1, 'Mine', '["title"]'), ('`+copied2+`', 0, 1, 'Mine too', '["title"]')`)
	duplicate(t, root, "Saga/Saga 001.cbz", "Saga/Saga 001 copy.cbz")
	duplicate(t, root, "Saga/Saga 002.cbz", "Saga/Saga 002 copy.cbz")
	mustScan(t, srv, root)
	if got := listed(t, srv, "saga"); got != "Saga 001, Saga 002 copy, Saga 002" { // someone typed a title for both
		t.Errorf("listed: %s", got)
	}
	p, err := st.GetProgress(one)
	if err != nil || p.CurrentPage != 9 {
		t.Errorf("place %+v %v", p, err)
	}
	var marks int
	st.DB().QueryRow(`SELECT COUNT(*) FROM bookmarks WHERE comic_id = ?`, one).Scan(&marks)
	if marks != 2 {
		t.Errorf("%d bookmarks", marks)
	}

	// Details written into one of them don't bring the copy back.
	info2 := func(rel string) {
		b, _ := os.ReadFile(filepath.Join(root, rel))
		info20(t, root, rel, "<Title>Written by LCS</Title>")
		if a, _ := os.ReadFile(filepath.Join(root, rel)); slices.Equal(a, b) {
			t.Fatal("not changed")
		}
	}
	info2("Saga/Saga 001.cbz")
	mustScan(t, srv, root)
	if got := listed(t, srv, "saga"); got != "Saga 001, Saga 002 copy, Saga 002" {
		t.Errorf("listed after writing details: %s", got)
	}

	// The one that is listed goes, and its copy takes its place.
	duplicate(t, root, "Saga/Saga 001.cbz", "Saga/Saga 001 copy.cbz")
	mustScan(t, srv, root)
	os.Remove(filepath.Join(root, "Saga/Saga 001.cbz"))
	mustScan(t, srv, root)
	if got := listed(t, srv, "saga"); got != "Saga 001 copy, Saga 002 copy, Saga 002" {
		t.Errorf("listed after deleting: %s", got)
	}
	if p, err := st.GetProgress(copied); err != nil || p.CurrentPage != 9 {
		t.Errorf("place of the copy %+v %v", p, err)
	}
}

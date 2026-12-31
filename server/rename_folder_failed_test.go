package server

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

// treeText lists every folder and file below dir, with what is in the files.
func treeText(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		fmt.Fprint(&out, rel)
		if e.Type().IsRegular() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(&out, " %x", sha256.Sum256(b))
		}
		fmt.Fprintln(&out)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// Renaming a series' folder moves the folder first and then every row about its
// comics. When any of those can't be saved, the folder has its old name again and
// the library says what it did.
func TestFailedFolderRenameChangesNothing(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	srv.ComicDirs, srv.CoverDir = []string{root}, t.TempDir()
	for _, f := range []string{"Saga/Saga 001.cbz", "Saga/Saga 002.cbz", "Saga/Paper Girls/Paper Girls 001.cbz", "Bone/Bone 001.cbz"} {
		addComic(t, root, f, f)
	}
	mustScan(t, srv, root)
	fillRows(t, srv.Store)
	os.WriteFile(filepath.Join(srv.CoverDir, store.CoverFile("series", "saga")), []byte("cover"), 0o644)
	rename := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.NewRouter().ServeHTTP(w, httptest.NewRequest("PUT", "/series/"+url.PathEscape("saga")+"/rename-folder", strings.NewReader(`{"name":"Saga (2012)"}`)))
		return w
	}
	tree, covers, rows := treeText(t, root), treeText(t, srv.CoverDir), dumpRows(t, srv.Store)

	// One table after another refuses, from the first that is written to the last.
	for _, table := range []string{"series", "issues", "reading_progress", "bookmarks", "issue_match", "series_match", "queue_series", "collection_series", "reading_sessions"} {
		for _, what := range []string{"UPDATE", "INSERT", "DELETE"} {
			if _, err := srv.Store.DB().Exec(`CREATE TRIGGER full_` + what + ` BEFORE ` + what + ` ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END`); err != nil {
				t.Fatal(err)
			}
		}
		if w := rename(); w.Code != http.StatusInternalServerError {
			t.Errorf("%s: want the failure of a full disk, got %d %s", table, w.Code, w.Body)
		}
		for _, what := range []string{"UPDATE", "INSERT", "DELETE"} {
			if _, err := srv.Store.DB().Exec(`DROP TRIGGER full_` + what); err != nil {
				t.Fatal(err)
			}
		}
		if got := treeText(t, root); got != tree {
			t.Fatalf("%s: the comics folder is\n%s\nand was\n%s", table, got, tree)
		}
		if got := treeText(t, srv.CoverDir); got != covers {
			t.Fatalf("%s: the covers are\n%s\nand were\n%s", table, got, covers)
		}
		wantDump(t, srv.Store, rows)
		var left int
		if err := srv.Store.DB().QueryRow(`SELECT COUNT(*) FROM renames`).Scan(&left); err != nil || left != 0 {
			t.Fatalf("%s: %d renames are still written down: %v", table, left, err)
		}
	}
	mustScan(t, srv, root) // nor does a scan find anything different
	wantDump(t, srv.Store, rows)

	if w := rename(); w.Code != http.StatusOK { // and it works once there is room
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(root, "Saga (2012)", "Saga 001.cbz")); err != nil {
		t.Error(err)
	}
}

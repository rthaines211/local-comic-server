package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// published is a scanned library with publisher folders, where every comic has a
// match and a place in it.
func published(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	addComic(t, root, "Marvel/Saga/Saga 001.cbz", "a")
	addComic(t, root, "Marvel/Saga/Saga 002.cbz", "b")
	addComic(t, root, "Marvel/X-Men/X-Men 001.cbz", "c")
	addComic(t, root, "DC/Saga/Saga 001.cbz", "d")
	srv := scanned(t, root)
	srv.ComicDirs = []string{root}
	addUserRows(t, srv.Store)
	exec(t, srv, `UPDATE reading_progress SET current_page = rowid`)
	return srv, root
}

// places is every comic with its series, place and match.
func places(t *testing.T, srv *Server) string {
	t.Helper()
	rows, err := srv.Store.DB().Query(`SELECT s.id, s.name, i.filename, i.id, p.current_page, m.upstream_id FROM issues i JOIN series s ON s.id = i.series_id
		LEFT JOIN reading_progress p ON p.comic_id = i.id LEFT JOIN issue_match m ON m.issue_id = i.id ORDER BY i.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a, b, c, d string
		var page, match *string
		if err := rows.Scan(&a, &b, &c, &d, &page, &match); err != nil {
			t.Fatal(err)
		}
		if page == nil || match == nil {
			t.Errorf("%s in %s lost its place or match", c, a)
			continue
		}
		out = append(out, strings.Join([]string{a, b, c, d, *page, *match}, " | "))
	}
	return strings.Join(out, "\n")
}

func onDisk(t *testing.T, root string) string {
	t.Helper()
	var out []string
	filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, fmt.Sprintf("%s (%d)", rel, fi.Size()))
		}
		return nil
	})
	slices.Sort(out)
	return strings.Join(out, "\n")
}

func callJSON(t *testing.T, h http.HandlerFunc, method, target, id, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	h(w, req)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return w.Code, out
}

// undoLast asks what can be undone and undoes it, as an app does.
func undoLast(t *testing.T, srv *Server) (what string, undone int) {
	t.Helper()
	_, out := callJSON(t, srv.HandleLastRenames, "GET", "/renames/last", "", "")
	b, ok := out["batch"].(map[string]any)
	if !ok {
		t.Fatalf("nothing to undo: %v", out)
	}
	code, rep := callJSON(t, srv.HandleUndoRenames, "POST", "/renames/undo", "", fmt.Sprintf(`{"id":%v}`, b["id"]))
	if code != 200 || len(rep["errors"].([]any)) > 0 {
		t.Fatalf("%d %v", code, rep)
	}
	return b["what"].(string), int(rep["undone"].(float64))
}

func TestFolderInAPublisherFolderIsRenamedAndUndone(t *testing.T) {
	srv, root := published(t)
	rows, disk := places(t, srv), onDisk(t, root)

	code, out := askRename(t, srv.HandleRenameFolder, "/", "marvel--saga", "Saga (2012)")
	if code != 200 || out["id"] != "marvel--saga-2012" {
		t.Fatalf("%d %v", code, out)
	}
	if got := namesIn(t, filepath.Join(root, "Marvel")); got != "Saga (2012), X-Men" {
		t.Errorf("on disk: %s", got)
	}
	wantRows(t, srv.Store, "marvel--saga-2012", 2)
	wantRows(t, srv.Store, "dc--saga", 1)
	renamed := places(t, srv)
	mustScan(t, srv, root) // finds everything as it is
	if got := places(t, srv); got != renamed {
		t.Errorf("a scan changed\n%s\nto\n%s", renamed, got)
	}

	if what, n := undoLast(t, srv); what != "Folder Saga" || n != 1 {
		t.Errorf("%s %d", what, n)
	}
	if got := onDisk(t, root); got != disk {
		t.Errorf("on disk: %s", got)
	}
	for range 2 {
		if got := places(t, srv); got != rows {
			t.Errorf("was\n%s\nis\n%s", rows, got)
		}
		mustScan(t, srv, root)
	}
}

func TestPatternWorksInAPublisherFolderAndIsUndone(t *testing.T) {
	srv, root := published(t)
	if err := srv.Store.SaveRenameTemplates(map[string]string{"default": "{series}: #{number:03}"}); err != nil {
		t.Fatal(err)
	}
	rows, disk := places(t, srv), onDisk(t, root)
	names := func(target string) string {
		code, out := callJSON(t, srv.HandleApplyTemplate, "POST", target, "marvel--saga", "")
		if code != 200 {
			t.Fatalf("%d %v", code, out)
		}
		var got []string
		for _, r := range out["results"].([]any) {
			m := r.(map[string]any)
			got = append(got, fmt.Sprintf("%v applied=%v conflict=%v", m["new_name"], m["applied"], m["conflict"]))
		}
		return strings.Join(got, ", ")
	}
	// The preview: the sign a network drive can't store is replaced.
	if got := names("/?dry_run=1"); got != "Saga - #001.cbz applied=false conflict=false, Saga - #002.cbz applied=false conflict=false" {
		t.Errorf("preview: %s", got)
	}
	if places(t, srv) != rows || onDisk(t, root) != disk {
		t.Error("the preview changed something")
	}
	if _, out := callJSON(t, srv.HandleLastRenames, "GET", "/", "", ""); out["batch"] != nil {
		t.Errorf("the preview can be undone: %v", out)
	}
	if got := names("/"); got != "Saga - #001.cbz applied=true conflict=false, Saga - #002.cbz applied=true conflict=false" {
		t.Errorf("applied: %s", got)
	}
	if got := namesIn(t, filepath.Join(root, "Marvel/Saga")); got != "Saga - #001.cbz, Saga - #002.cbz" {
		t.Errorf("on disk: %s", got)
	}
	wantRows(t, srv.Store, "marvel--saga", 2)
	mustScan(t, srv, root)
	wantRows(t, srv.Store, "marvel--saga", 2)

	if what, n := undoLast(t, srv); what != "Names from the pattern: Saga" || n != 2 {
		t.Errorf("%s %d", what, n)
	}
	if got := places(t, srv); got != rows {
		t.Errorf("was\n%s\nis\n%s", rows, got)
	}
	if got := onDisk(t, root); got != disk {
		t.Errorf("on disk: %s", got)
	}
}

func TestTypedEndingsAndSigns(t *testing.T) {
	srv, root := published(t)
	id := store.PathToID("Marvel/Saga/Saga 001.cbz")
	dir := filepath.Join(root, "Marvel/Saga")
	for _, c := range []struct{ typed, want string }{
		{"Saga 001.cbz", "Saga 001.cbz"},
		{"Saga 1.CBZ", "Saga 1.cbz"},
		{"Saga 1.cbz.cbz", "Saga 1.cbz"},
		{"Saga 1.cbr", "Saga 1.cbz"}, // the file is still a CBZ
		{"Saga 1.zip", "Saga 1.cbz"},
		{"Saga Vol.1", "Saga Vol.1.cbz"},
		{" Saga... ", "Saga....cbz"},
	} {
		code, out := askRename(t, srv.HandleRenameComic, "/", id, c.typed)
		if code != 200 || out["name"] != c.want {
			t.Fatalf("%q: %d %v", c.typed, code, out)
		}
		id = out["id"].(string)
		if got := namesIn(t, dir); !strings.Contains(got, c.want) {
			t.Errorf("%q on disk: %s", c.typed, got)
		}
	}
	disk := onDisk(t, root)
	for _, typed := range []string{"Saga: One", "Who?", `a/b`, `a\b`, "a|b", `say "hi"`, "a*", "a<b>", "CON", "lpt1", "a\nb", ".cbz", "", strings.Repeat("x", 300)} {
		if code, out := askRename(t, srv.HandleRenameComic, "/", id, typed); code != 400 || out["error"] == "" {
			t.Errorf("comic to %q: %d %v", typed, code, out)
		}
	}
	for _, typed := range []string{"Saga: One", "Who?", "Saga.", "NUL", "a/b"} {
		if code, out := askRename(t, srv.HandleRenameFolder, "/", "marvel--saga", typed); code != 400 || out["error"] == "" {
			t.Errorf("folder to %q: %d %v", typed, code, out)
		}
	}
	if got := onDisk(t, root); got != disk {
		t.Errorf("on disk: %s", got)
	}
}

func TestUndoAnswers(t *testing.T) {
	srv, _ := published(t)
	if code, out := callJSON(t, srv.HandleLastRenames, "GET", "/", "", ""); code != 200 || out["batch"] != nil {
		t.Errorf("%d %v", code, out)
	}
	for body, want := range map[string]int{`{"id":5}`: 409, `{}`: 400, `x`: 400} {
		if code, out := callJSON(t, srv.HandleUndoRenames, "POST", "/", "", body); code != want || out["error"] == nil {
			t.Errorf("%s: %d %v", body, code, out)
		}
	}
}

// The server died between the disk and the library. The scan at the next start
// must not take the comics for new ones.
func TestScanAfterARenameThatWasCutOff(t *testing.T) {
	for _, folder := range []bool{true, false} {
		srv, root := published(t)
		was, now := "Marvel/Saga", "Marvel/Saga (2012)"
		if !folder {
			was, now = "Marvel/Saga/Saga 001.cbz", "Marvel/Saga/Saga #1.cbz"
		}
		r := store.Rename{IsFolder: folder, Root: root, Was: filepath.Join(root, was), Now: filepath.Join(root, now)}
		var err error
		if r.Batch, err = srv.Store.NewRenameBatch("x", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := srv.Store.StartRename(r); err != nil {
			t.Fatal(err)
		}
		rows, disk := places(t, srv), onDisk(t, root)
		if err := os.Rename(r.Was, r.Now); err != nil {
			t.Fatal(err)
		}
		mustScan(t, srv, root)
		id := "marvel--saga"
		if folder {
			id = "marvel--saga-2012"
		}
		wantRows(t, srv.Store, id, 2)
		undoLast(t, srv)
		mustScan(t, srv, root)
		if got := places(t, srv); got != rows {
			t.Errorf("was\n%s\nis\n%s", rows, got)
		}
		if got := onDisk(t, root); got != disk {
			t.Errorf("on disk: %s", got)
		}
	}
}

package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/macbridge"
	"github.com/rthaines211/gutter-server/store"
)

const aliasHead = "book\x00\x00\x00\x00mark\x00\x00\x00\x00"

// makeAlias makes an alias as the Finder does. On other systems than a Mac it is
// a stand-in, which the tests can follow.
func makeAlias(t *testing.T, target, path string) {
	t.Helper()
	if macbridge.FollowsAliases {
		if err := macbridge.WriteAlias(target, path); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := os.WriteFile(path, []byte(aliasHead+target), 0o644); err != nil {
		t.Fatal(err)
	}
	wasFollows, wasResolve := followsAliases, resolveAlias
	t.Cleanup(func() { followsAliases, resolveAlias = wasFollows, wasResolve })
	followsAliases = true
	resolveAlias = func(path string) (string, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		target, ok := strings.CutPrefix(string(b), aliasHead)
		if !ok {
			return "", errors.New("not an alias")
		}
		_, err = os.Stat(target)
		return target, err
	}
}

// realTemp is a temporary folder by the path macOS gives it (/private/var).
func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func idsOfSeries(t *testing.T, srv *Server) string {
	t.Helper()
	ids, err := srv.Store.ListSeriesIDs()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	return strings.Join(ids, " ")
}

func TestAliasToAFolderIsFollowed(t *testing.T) {
	srv, _ := coverServer(t)
	root, disk := realTemp(t), realTemp(t)
	srv.ComicDirs = []string{root}
	page := picture(t, 60, 90, red)
	comic := func(parts ...string) { t.Helper(); writeZipOf(t, filepath.Join(parts...), "1.jpg", page) }
	comic(root, "Saga", "Saga 001.cbz")
	comic(disk, "Marvel", "Thor", "Thor 001.cbz")
	comic(disk, "Marvel", "Hulk", "Hulk 001.cbz")
	comic(disk, "Image", "Paper Girls", "Paper Girls 001.cbz")
	marvel := filepath.Join(root, "Marvel alias")
	makeAlias(t, filepath.Join(disk, "Marvel"), marvel)
	makeAlias(t, filepath.Join(disk, "Image"), filepath.Join(disk, "Marvel", "Vol. 2")) // behind the other one
	makeAlias(t, filepath.Join(root, "Saga"), filepath.Join(root, "Again"))             // in the library already
	makeAlias(t, filepath.Dir(root), filepath.Join(root, "Up"))                         // the library is in it
	makeAlias(t, filepath.Join(root, "Saga", "Saga 001.cbz"), filepath.Join(root, "One comic"))
	os.WriteFile(filepath.Join(root, "Notes"), []byte("book of notes, no alias"), 0o644)

	scan := func(want string) {
		t.Helper()
		if err := ScanLibrary(srv.chosenDirs(), srv.Store, srv.CoverDir, nil); err != nil {
			t.Fatal(err)
		}
		if got := idsOfSeries(t, srv); got != want {
			t.Errorf("series: %s, want %s", got, want)
		}
	}
	const all = "hulk paper-girls saga thor"
	scan(all)
	scan(all)
	router := srv.NewRouter()
	thor := pathToID("Thor/Thor 001.cbz")
	for _, url := range []string{"/comics/" + thor + "/pages/0", "/library/thor/cover", "/comics/" + pathToID("Paper Girls/Paper Girls 001.cbz") + "/info"} {
		if rec := get(router, url); rec.Code != 200 {
			t.Errorf("%s: %d %s", url, rec.Code, rec.Body)
		}
	}
	why := func(path, want string) {
		t.Helper()
		w, err := srv.whyNotListed(context.Background(), path)
		if err != nil || w.Code != whyAlias || !strings.Contains(w.Text, want) {
			t.Errorf("why %s: %+v %v", path, w, err)
		}
	}
	why(marvel, "lists the comics in the folder it leads to")
	why(filepath.Join(root, "Again"), "in your library already")
	why(filepath.Join(root, "One comic"), "alias to a file")

	// After a restart, and with the drive away: nothing is lost.
	again, err := srv.Store.Aliases()
	if err != nil || len(again) != 2 {
		t.Fatalf("aliases: %v %v", again, err)
	}
	mustExec(t, srv.Store, `INSERT INTO reading_progress (comic_id, current_page, total_pages) VALUES ('`+thor+`', 0, 1)`)
	away := disk + " away"
	if err := os.Rename(disk, away); err != nil {
		t.Fatal(err)
	}
	if macbridge.FollowsAliases {
		// macOS finds a folder that was renamed. An unplugged drive isn't there.
		was := resolveAlias
		resolveAlias = func(string) (string, error) { return "", errors.New("not there") }
		defer func() { resolveAlias = was }()
		scan(all)
		resolveAlias = was
	} else {
		scan(all)
	}
	if err := os.Rename(away, disk); err != nil {
		t.Fatal(err)
	}
	scan(all)

	// The alias goes, and with it the series, and they come back with it.
	if err := os.Rename(marvel, filepath.Join(disk, "kept")); err != nil {
		t.Fatal(err)
	}
	scan("saga")
	if got := store.LibraryRoots(); len(got) != 1 {
		t.Errorf("library folders: %v", got)
	}
	if rec := get(router, "/comics/"+thor+"/pages/0"); rec.Code != 404 {
		t.Errorf("a page of a folder that is out: %d", rec.Code)
	}
	if err := os.Rename(filepath.Join(disk, "kept"), marvel); err != nil {
		t.Fatal(err)
	}
	scan(all)
}

func TestAliasOnAnotherSystemIsExplained(t *testing.T) {
	srv, _ := coverServer(t)
	root := srv.ComicDirs[0]
	was := followsAliases
	followsAliases = false
	defer func() { followsAliases = was }()
	path := filepath.Join(root, "Marvel alias")
	os.WriteFile(path, []byte(aliasHead+"and so on"), 0o644)
	if err := ScanLibrary(srv.ComicDirs, srv.Store, "", nil); err != nil {
		t.Fatal(err)
	}
	if w, err := srv.whyNotListed(context.Background(), path); err != nil || w.Code != whyAlias || !strings.Contains(w.Text, "only LCS on a Mac") {
		t.Errorf("%+v %v", w, err)
	}
}

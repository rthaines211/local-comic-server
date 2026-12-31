package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/rthaines211/gutter-server/config"
)

func TestWantedUser(t *testing.T) {
	for _, c := range []struct {
		puid, pgid string
		uid, gid   int
		set        bool
		wrong      string
	}{
		{"", "", 0, 0, false, ""},
		{"1000", "100", 1000, 100, true, ""},
		{"1000", "", 1000, 1000, true, ""},
		{" 99 ", "100", 99, 100, true, ""},
		{"0", "0", 0, 0, true, ""},
		{"ryan", "", 0, 0, false, "PUID"},
		{"-1", "", 0, 0, false, "PUID"},
		{"1000", "users", 0, 0, false, "PGID"},
		{"", "100", 0, 0, false, "without PUID"},
	} {
		uid, gid, set, err := wantedUser(func(name string) string { return map[string]string{"PUID": c.puid, "PGID": c.pgid}[name] })
		if uid != c.uid || gid != c.gid || set != c.set || (err != nil) != (c.wrong != "") || err != nil && !strings.Contains(err.Error(), c.wrong) {
			t.Errorf("%q %q: %d %d %v %v", c.puid, c.pgid, uid, gid, set, err)
		}
	}
}

func TestOwnFoldersIsNeverEverything(t *testing.T) {
	if dirs, err := ownFolders(&config.Config{DBPath: "/gutter.db", CoverDir: "/data/covers"}); err == nil {
		t.Errorf("would give away %v", dirs)
	}
}

func ownerOf(t *testing.T, path string) int {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return int(fi.Sys().(*syscall.Stat_t).Uid)
}

// The server's own files get the new owner. Comics never do, wherever they are,
// nor a drive somebody mounted in the data folder, nor what a link leads to.
func TestGiveToLeavesComicsAlone(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("only root can give files away")
	}
	top := t.TempDir()
	data := filepath.Join(top, "data")
	file := func(rel string) string {
		path := filepath.Join(top, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ours := []string{file("data/config.yaml"), file("data/gutter.db"), file("data/covers/page_thumbs/ab/1.jpg"), file("data/db-backups/x.db"), data}
	not := []string{file("data/comics/Saga/1.cbz"), file("data/other drive/1.cbz"), file("elsewhere/1.cbz")}
	if err := os.Symlink(filepath.Join(top, "elsewhere"), filepath.Join(data, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(data, "comics"), filepath.Join(top, "comics")); err != nil {
		t.Fatal(err)
	}
	give := func() int {
		n, err := giveTo(1234, 1235, []string{data, filepath.Join(data, "covers")},
			[]string{filepath.Join(top, "comics")}, []string{"/", filepath.Join(data, "other drive"), filepath.Join(data, "covers")})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := give(); n == 0 {
		t.Error("nothing given")
	}
	for _, path := range ours {
		if ownerOf(t, path) != 1234 {
			t.Errorf("%s isn't given", path)
		}
	}
	for _, path := range not {
		if ownerOf(t, path) != 0 || ownerOf(t, filepath.Dir(path)) != 0 {
			t.Errorf("%s is given away", path)
		}
	}
	if n := give(); n != 0 {
		t.Errorf("%d given again", n)
	}
}

func TestUnescapeMount(t *testing.T) {
	if got := unescapeMount(`/data/other\040drive`); got != "/data/other drive" {
		t.Error(got)
	}
}

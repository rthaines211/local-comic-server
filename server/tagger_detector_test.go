package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rthaines211/gutter-server/tagger"
)

// PageMeta reads page count/names from the archive central directory.
func TestPageMetaReadsCentralDir(t *testing.T) {
	srv, comicFile := setupComicTest(t) // existing helper (cbz fixture has 3 pages)
	id := pathToID(comicFile)
	n, names, err := srv.PageMeta(id)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 || len(names) != 3 {
		t.Fatalf("want 3 pages, got count=%d names=%d", n, len(names))
	}
}

// RecentlyActive flips true right after a page is served, false initially.
func TestRecentlyActive(t *testing.T) {
	srv, _ := setupComicTest(t)
	if srv.RecentlyActive() {
		t.Error("should be idle initially")
	}
	srv.notePageServed()
	if !srv.RecentlyActive() {
		t.Error("should be active right after a page serve")
	}
}

// A comic whose drive is away says so, one that is broken doesn't.
func TestAwayIsNotBroken(t *testing.T) {
	srv, comicFile := setupComicTest(t)
	id := pathToID(comicFile)
	comicFile = filepath.Join(srv.ComicDirs[0], comicFile)
	if err := os.WriteFile(comicFile, []byte("no comic"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.PageMeta(id); err == nil || errors.Is(err, tagger.ErrAway) {
		t.Errorf("broken: %v", err)
	}
	if err := os.Remove(comicFile); err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.PageMeta(id); !errors.Is(err, tagger.ErrAway) {
		t.Errorf("away: %v", err)
	}
	if _, err := srv.Detect(id); !errors.Is(err, tagger.ErrAway) {
		t.Errorf("away: %v", err)
	}
}

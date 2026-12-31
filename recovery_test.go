package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/store"
)

func TestStartWithDamagedSettingsFindsLibraryAndFolders(t *testing.T) {
	dir := t.TempDir()
	comics := filepath.Join(dir, "comics")
	old, err := store.NewStore(filepath.Join(dir, "gutter.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := old.UpsertSeries(store.Series{ID: "saga", Name: "Saga", FolderPath: filepath.Join(comics, "Saga"), IssueCount: 1}); err != nil {
		t.Fatal(err)
	}
	if err := old.ReplaceIssues("saga", []store.Issue{{ID: "U2FnYS9TYWdhIDAwMS5jYno", SeriesID: "saga", Filename: "Saga 001.cbz"}}); err != nil {
		t.Fatal(err)
	}
	old.Close()
	path := filepath.Join(dir, "config.yaml")
	os.WriteFile(path, []byte("\x00\x00\x00\x00"), 0o600)

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := openLibrary(cfg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foldersAfterDamage(cfg, db)
	if n, _ := db.SeriesCount(); n != 1 {
		t.Errorf("another library was opened: %s", cfg.DBPath)
	}
	if !slices.Equal(cfg.ComicDirs, []string{comics}) {
		t.Errorf("comics folders = %v, want %s", cfg.ComicDirs, comics)
	}
	ns, _ := db.Notices()
	if len(ns) != 1 || ns[0].Kind != store.NoticeSettings || !strings.Contains(ns[0].Text, cfg.Damage.Kept) {
		t.Errorf("notices = %+v", ns)
	}
	db.Close()

	// Starting once more is not a second notice.
	if cfg, err = config.Load(path); err != nil {
		t.Fatal(err)
	}
	if db, err = openLibrary(cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if ns, _ := db.Notices(); len(ns) != 1 {
		t.Errorf("notices after two starts = %d", len(ns))
	}
}

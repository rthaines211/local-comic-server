package config

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func damagedCopies(t *testing.T, path string) []string {
	t.Helper()
	got, err := filepath.Glob(filepath.Join(filepath.Dir(path), "config-damaged-*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDamagedFileStartsWithWhatItStillSays(t *testing.T) {
	body := "port: 9191\ncomic_dirs:\n  - /my/comics\nscan_interval: \"6h\ndb_path: /my/library.db\ncache_max_items: lots\n\x00\x00{{{\n"
	path := writeCfg(t, body)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("a damaged file must not stop the start: %v", err)
	}
	if cfg.Port != 9191 || cfg.DBPath != "/my/library.db" || !slices.Equal(cfg.ComicDirs, []string{"/my/comics"}) {
		t.Errorf("port %d, db %q, dirs %v: the readable settings were lost", cfg.Port, cfg.DBPath, cfg.ComicDirs)
	}
	if cfg.ScanInterval != "30m" || cfg.CacheMaxItems != 500 || !cfg.WritebackDisabled {
		t.Errorf("the damaged settings aren't the normal ones: %q %d %v", cfg.ScanInterval, cfg.CacheMaxItems, cfg.WritebackDisabled)
	}
	d := cfg.Damage
	if d == nil || !d.New || !d.Has("comic_dirs") || d.Has("scan_interval") {
		t.Fatalf("damage = %+v", d)
	}
	if kept, _ := os.ReadFile(d.Kept); string(kept) != body {
		t.Errorf("the damaged file wasn't kept as it was: %q", kept)
	}
	if fi, _ := os.Stat(d.Kept); fi.Mode().Perm() != 0o600 {
		t.Errorf("the copy can hold passwords and has mode %v", fi.Mode())
	}
	if now, _ := os.ReadFile(path); string(now) != body {
		t.Error("starting changed the damaged file itself")
	}

	// Starting again is not new damage.
	again, err := Load(path)
	if err != nil || again.Damage == nil || again.Damage.New || again.Damage.Kept != d.Kept {
		t.Errorf("second start: %v, %+v", err, again.Damage)
	}
	if got := damagedCopies(t, path); len(got) != 1 {
		t.Errorf("copies = %v, want one", got)
	}

	// A change made in the app puts a good file in its place.
	if err := again.SetScanInterval("1h0m0s"); err != nil {
		t.Fatal(err)
	}
	fixed, err := Load(path)
	if err != nil || fixed.Damage != nil || fixed.Port != 9191 || fixed.ScanInterval != "1h0m0s" {
		t.Errorf("after a save: %v, %+v", err, fixed)
	}
	if kept, _ := os.ReadFile(d.Kept); string(kept) != body {
		t.Error("the save touched the kept copy")
	}
}

func TestFileOfZerosGivesNormalSettings(t *testing.T) {
	path := writeCfg(t, string(bytes.Repeat([]byte{0}, 4096))) // what a power cut leaves
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 8081 || cfg.DBPath != "gutter.db" || cfg.Damage == nil || len(cfg.Damage.Read) != 0 {
		t.Errorf("got %+v, damage %+v", cfg, cfg.Damage)
	}
}

func TestDamagedFileIsNotOverwrittenWithoutACopy(t *testing.T) {
	path := writeCfg(t, "port: [\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Damage.Kept, cfg.Damage.KeepErr = "", os.ErrPermission
	if err := cfg.SetScanInterval("off"); err == nil {
		t.Error("the only copy of the damaged file was overwritten")
	}
	if now, _ := os.ReadFile(path); string(now) != "port: [\n" {
		t.Errorf("file = %q", now)
	}
}

func TestScanByHandSurvivesARestart(t *testing.T) {
	path := writeCfg(t, "comic_dirs: [/x]\n")
	cfg, _ := Load(path)
	if err := cfg.SetScanInterval(""); err != nil {
		t.Fatal(err)
	}
	if again, _ := Load(path); again.ScanInterval != "off" {
		t.Errorf("scan_interval after a restart = %q, want off", again.ScanInterval)
	}
}

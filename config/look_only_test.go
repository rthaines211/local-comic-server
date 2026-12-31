package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookOnly(t *testing.T) {
	for _, c := range []struct {
		file, env string
		want      bool
	}{
		{"", "", false},
		{"look_only: true\n", "", true},
		{"", "true", true},
		{"look_only: true\n", "false", false},
		// Settings that can't be read don't open the library to changes.
		{"look_only: ture\n", "", true},
		{"look_only: true\nport: [\n", "", true},
		{"look_only: false\nport: [\n", "", false},
	} {
		t.Setenv("GUTTER_LOOK_ONLY", c.env)
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("writeback_disabled: false\nauto_pipeline: true\n"+c.file), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.LookOnly != c.want {
			t.Errorf("%q with %q: %v", c.file, c.env, cfg.LookOnly)
		}
		if c.want && (!cfg.WritebackDisabled || cfg.AutoPipeline) {
			t.Errorf("%q: LCS goes on changing comics by itself", c.file)
		}
	}
	t.Setenv("GUTTER_LOOK_ONLY", "yess")
	if _, err := Load(filepath.Join(t.TempDir(), "config.yaml")); err == nil {
		t.Error("a typo is taken for off")
	}
}

// Turned off again, everything is as it was.
func TestLookOnlyKeepsTheOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("writeback_disabled: false\nauto_pipeline: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUTTER_LOOK_ONLY", "true")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUTTER_LOOK_ONLY", "")
	if cfg, err = Load(path); err != nil {
		t.Fatal(err)
	}
	if cfg.LookOnly || cfg.WritebackDisabled || !cfg.AutoPipeline {
		t.Errorf("saved: look only %v, writeback off %v, pipeline %v", cfg.LookOnly, cfg.WritebackDisabled, cfg.AutoPipeline)
	}
}

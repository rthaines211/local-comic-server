package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestMain(m *testing.M) {
	if path := os.Getenv("LCS_TEST_SAVE_CONFIG"); path != "" {
		saveForever(path)
	}
	os.Exit(m.Run())
}

func saveForever(path string) {
	c, err := Load(path)
	if err != nil {
		panic(err)
	}
	for i := 0; ; i++ {
		c.mu.Lock()
		c.ComicDirs = []string{"/" + strings.Repeat("a", 1+i%7*5000)} // long and short in turn
		c.mu.Unlock()
		if err := c.Save(); err != nil {
			panic(err)
		}
	}
}

// Whenever the server is stopped, the settings file is whole.
func TestSettingsSurviveBeingStoppedWhileSaving(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("port: 9000\nend: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "LCS_TEST_SAVE_CONFIG="+path)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(10+i) * time.Millisecond)
		cmd.Process.Kill()
		cmd.Wait()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var c Config
		if err := yaml.Unmarshal(data, &c); err != nil || c.Port != 9000 {
			t.Fatalf("stop %d: %v, port %d, %d bytes", i, err, c.Port, len(data))
		}
	}
	files, _ := os.ReadDir(filepath.Dir(path))
	if len(files) > 2 {
		t.Errorf("%d files left behind", len(files)-1)
	}
}

func TestSavingKeepsALink(t *testing.T) {
	dir := t.TempDir()
	real, link := filepath.Join(dir, "real.yaml"), filepath.Join(dir, "config.yaml")
	os.WriteFile(real, []byte("port: 9000\n"), 0o644)
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	c, err := Load(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetScanInterval("off"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link is a file now")
	}
	fi, _ := os.Stat(real)
	if data, _ := os.ReadFile(real); !strings.Contains(string(data), `scan_interval: "off"`) || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %s", fi.Mode(), data)
	}
}

func TestOverwriteLeavesNothingOfALongerFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(path, []byte(strings.Repeat("old ", 100)), 0o600)
	if err := overwrite(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "new" {
		t.Errorf("%q", data)
	}
}

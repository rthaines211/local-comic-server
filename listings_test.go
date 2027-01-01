package main

import (
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const updateListings = "scripts/update-listings.sh"

// Two of the three listings once stood at the very first version for a whole release.
func TestListingsNameTheSameVersion(t *testing.T) {
	if out, err := exec.Command(updateListings, "--check").CombinedOutput(); err != nil {
		t.Errorf("run %s: %v\n%s", updateListings, err, out)
	}
}

func TestUpdateListings(t *testing.T) {
	dir := t.TempDir()
	const (
		brew   = "packaging/homebrew/gutter-server.rb"
		casa   = "packaging/casaos/GutterServer/docker-compose.yml"
		unraid = "templates/gutter-server.xml"
	)
	for _, f := range []string{updateListings, brew, casa, unraid} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		to := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	read := func(f string) string {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	trial := filepath.Join(dir, "trial.tar.gz")
	if err := os.WriteFile(trial, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(dir, updateListings), args...)
		cmd.Env = append(os.Environ(), "LISTINGS_TRIAL="+trial)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	before := read(brew) + read(casa) + read(unraid)
	for _, bad := range [][]string{{"9.8", "x"}, {"9.8.7", "a & b"}, {"9.8.7", "two\nlines"}, {"9.8.7", "x", "today"}, {"9.8.7"}} {
		if out, err := run(bad...); err == nil {
			t.Errorf("%q was taken: %s", bad, out)
		}
	}
	if read(brew)+read(casa)+read(unraid) != before {
		t.Fatal("a refused one changed a listing")
	}

	if out, err := run("9.8.7", "Opens comics: faster, it's true.", "2027-01-31"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := run("--check"); err != nil || strings.Count(out, " 9.8.7\n") != 3 {
		t.Errorf("the check after it: %v\n%s", err, out)
	}
	const sha = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" // of "hello"
	if s := read(brew); !strings.Contains(s, `/v9.8.7.tar.gz"`) || !strings.Contains(s, `sha256 "`+sha+`"`) {
		t.Errorf("Homebrew:\n%s", s[:600])
	}
	var app struct {
		Services map[string]struct{ Image string }
		Casa     struct {
			Version  string
			UpdateAt string            `yaml:"update_at"`
			Notes    map[string]string `yaml:"release_notes"`
			Tagline  map[string]string
		} `yaml:"x-casaos"`
	}
	if err := yaml.Unmarshal([]byte(read(casa)), &app); err != nil {
		t.Fatal(err)
	}
	if c := app.Casa; !strings.HasSuffix(app.Services["gutter-server"].Image, ":9.8.7") || c.Version != "9.8.7" ||
		c.UpdateAt != "2027-01-31" || c.Notes["en_US"] != "Opens comics: faster, it's true." || c.Tagline["en_US"] == c.Notes["en_US"] {
		t.Errorf("CasaOS: %+v", app)
	}
	var box struct{ Changes, Repository string }
	if err := xml.Unmarshal([]byte(read(unraid)), &box); err != nil {
		t.Fatal(err)
	}
	if box.Changes != "9.8.7: Opens comics: faster, it's true." || !strings.HasSuffix(box.Repository, ":latest") {
		t.Errorf("Unraid: %+v", box)
	}
}

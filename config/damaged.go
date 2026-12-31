package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Damage says what was done about a settings file that can't be read. The
// server starts all the same: one that doesn't start serves no comics, and the
// app that runs it would only start it again and again.
type Damage struct {
	Err     error    // what is wrong with the file
	Kept    string   // the copy of the damaged file; "" when it couldn't be made
	New     bool     // the copy was made just now, so this damage is new
	KeepErr error    // why it couldn't
	Read    []string // the settings that could still be read
}

// Has reports whether a setting could still be read from the damaged file.
func (d *Damage) Has(key string) bool {
	for _, k := range d.Read {
		if k == key {
			return true
		}
	}
	return false
}

// now is a var for tests.
var now = time.Now

var topKey = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)[ \t]*:`)

// salvage keeps a copy of a damaged file and takes each setting from it that
// can still be read by itself. The rest stay at their defaults. The file is
// left as it is; the next Save replaces it.
func (c *Config) salvage(data []byte, why error) {
	d := &Damage{Err: why}
	c.Damage = d
	d.Kept, d.New, d.KeepErr = keepDamaged(c.path, data)

	var blocks [][]string // a top-level key's line and the ones under it
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case topKey.MatchString(line):
			blocks = append(blocks, []string{line})
		case len(blocks) > 0:
			blocks[len(blocks)-1] = append(blocks[len(blocks)-1], line)
		}
	}
	for _, b := range blocks {
		// Damage in the lines under a value ("port: 8081", then rubbish) doesn't
		// cost the value.
		if !c.takeSetting(strings.Join(b, "\n")) && len(b) > 1 {
			c.takeSetting(b[0])
		}
	}
}

// takeSetting reads one top-level setting into c, or leaves c as it was.
func (c *Config) takeSetting(text string) bool {
	var node map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(text), &node); err != nil || len(node) != 1 {
		return false
	}
	if err := yaml.Unmarshal([]byte(text), &Config{}); err != nil {
		return false
	}
	for key, v := range node {
		if v.Tag == "!!null" {
			return false // "comic_dirs:" with its list gone says nothing
		}
		if err := yaml.Unmarshal([]byte(text), c); err != nil {
			return false
		}
		c.Damage.Read = append(c.Damage.Read, key)
	}
	return true
}

// keepDamaged copies a damaged settings file beside itself, once: the server
// may start many times before anything replaces the file.
func keepDamaged(path string, data []byte) (kept string, isNew bool, err error) {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs // it is shown to the user
	}
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext) + "-damaged-"
	if old, err := os.ReadDir(filepath.Dir(path)); err == nil {
		for _, e := range old {
			p := filepath.Join(filepath.Dir(path), e.Name())
			if !strings.HasPrefix(p, stem) || !e.Type().IsRegular() {
				continue
			}
			if was, err := os.ReadFile(p); err == nil && bytes.Equal(was, data) {
				return p, false, nil
			}
		}
	}
	stamp := now().Format("2006-01-02-150405")
	for n := 1; ; n++ {
		kept = stem + stamp + ext
		if n > 1 {
			kept = fmt.Sprintf("%s%s-%d%s", stem, stamp, n, ext)
		}
		f, err := os.OpenFile(kept, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // it can hold passwords
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(kept)
			return "", false, err
		}
		return kept, true, nil
	}
}

// UseLibraryFile sets the library file, with its covers beside it, when the
// damaged settings no longer say where it is.
func (c *Config) UseLibraryFile(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.DBPath = path
	if !c.Damage.Has("cover_dir") {
		c.CoverDir = filepath.Join(filepath.Dir(path), "covers")
	}
}

// UseComicDirs does the same for the comics folders.
func (c *Config) UseComicDirs(dirs []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ComicDirs = dirs
}

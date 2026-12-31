package wholeserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Starting and stopping the finished program: it starts, it starts with a folder
// away, it doesn't without a password or with its port taken, and it stops when
// told to.

// files is what is in dir now, by name. Not of -shm files: those are SQLite's
// scratch memory, which only looking at a library changes.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && !strings.HasSuffix(path, "-shm") {
			b, _ := os.ReadFile(path)
			out[strings.TrimPrefix(path, dir)] = fmt.Sprintf("%d %x", len(b), sha256.Sum256(b))
		}
		return nil
	})
	return out
}

// refuses runs the program with these arguments and wants it to end by itself,
// with this as its reason on the last line.
func refuses(t *testing.T, want string, env []string, arguments ...string) {
	t.Helper()
	path, err := build()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, arguments...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "GUTTER_") })
	cmd.Env = append(cmd.Env, env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	late := time.AfterFunc(15*time.Second, func() { cmd.Process.Kill() })
	defer late.Stop()
	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Errorf("it ended with %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if last := lines[len(lines)-1]; !strings.Contains(last, "stopped because: ") || !strings.Contains(last, want) {
		t.Errorf("its last line is %q, without %q", last, want)
	}
}

func aLibrary(t *testing.T) (data, comics string) {
	t.Helper()
	data, comics = t.TempDir(), t.TempDir()
	for _, name := range []string{"Saga", "Hellboy"} {
		if err := os.MkdirAll(filepath.Join(comics, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(comics, name, name+" 001.cbz"), zipped(t, three()...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return data, comics
}

func TestStartsAndStops(t *testing.T) {
	t.Parallel()
	data, comics := aLibrary(t)
	s := start(t, data, comics)
	s.scan(t, time.Minute)
	if got := s.library(t); len(got) != 2 {
		t.Fatalf("listed %v", got)
	}
	s.stop(t)
	if code := s.cmd.ProcessState.ExitCode(); code != 0 {
		t.Errorf("it stopped with code %d", code)
	}
	if fi, err := os.Stat(filepath.Join(data, "gutter.db-wal")); err == nil && fi.Size() > 0 {
		t.Errorf("%d bytes are still beside the library", fi.Size())
	}
	s = start(t, data, comics)
	if got := s.library(t); len(got) != 2 {
		t.Errorf("after a restart: %v", got)
	}
}

// A folder that is away when it starts keeps its series, also through a scan.
func TestStartsWithAFolderAway(t *testing.T) {
	t.Parallel()
	data, comics := aLibrary(t)
	more := filepath.Join(t.TempDir(), "Drive")
	if err := os.MkdirAll(filepath.Join(more, "Thor"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(more, "Thor", "Thor 001.cbz"), zipped(t, three()...), 0o644)
	s := start(t, data, comics, more)
	s.scan(t, time.Minute)
	s.stop(t)
	if err := os.Rename(more, more+" away"); err != nil {
		t.Fatal(err)
	}
	s = start(t, data, comics, more)
	http.Post(s.url+"/library/refresh", "", nil)
	time.Sleep(time.Second)
	if got := s.library(t); len(got) != 3 {
		t.Errorf("with a folder away it lists %v", got)
	}
}

func TestDoesNotStartWithoutAPassword(t *testing.T) {
	t.Parallel()
	data, comics := aLibrary(t)
	config := filepath.Join(data, "config.yaml")
	os.WriteFile(config, fmt.Appendf(nil, "port: 0\ndb_path: %q\ncomic_dirs: [%q]\n", filepath.Join(data, "gutter.db"), comics), 0o600)
	before := files(t, data)
	refuses(t, "no password", nil, "-config", config)
	if now := files(t, data); fmt.Sprint(now) != fmt.Sprint(before) {
		t.Errorf("it left %v", now)
	}
}

// A second LCS on the same library, while the first one works: it leaves before
// it reads or writes anything there. It has other comics folders here, so that
// it would drop every series if it got that far.
func TestASecondCopyTouchesNothing(t *testing.T) {
	t.Parallel()
	data, comics := aLibrary(t)
	s := start(t, data, comics)
	s.scan(t, time.Minute)
	time.Sleep(1500 * time.Millisecond) // the first one reads details after its scan
	was, _ := os.ReadFile(filepath.Join(data, "config.yaml"))
	var settings map[string]any
	if err := json.Unmarshal(was, &settings); err != nil {
		t.Fatal(err)
	}
	settings["comic_dirs"] = []string{t.TempDir()}
	b, _ := json.Marshal(settings)
	second := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(second, b, 0o600)

	before := files(t, data)
	refuses(t, "Another app uses port", []string{"GUTTER_AUTH=off"}, "-config", second)
	now := files(t, data)
	for name := range now {
		if now[name] != before[name] {
			t.Errorf("%s changed: %s, was %s", name, now[name], before[name])
		}
	}
	if len(now) != len(before) {
		t.Errorf("there are %d files, there were %d", len(now), len(before))
	}
	if got := s.library(t); len(got) != 2 {
		t.Errorf("the first one lists %v now", got)
	}
}

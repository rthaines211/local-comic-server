// Package wholeserver tries the program itself: it builds the server, runs it
// on made-up libraries and asks it what a device would ask. What one part of it
// does is tested where that part is.
package wholeserver

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// build makes the server, or takes the finished one that scripts/check-server.sh names.
var build = sync.OnceValues(func() (string, error) {
	if finished := os.Getenv("LCS_SERVER"); finished != "" {
		return finished, nil
	}
	dir, err := os.MkdirTemp("", "wholeserver")
	if err != nil {
		return "", err
	}
	program = filepath.Join(dir, "gutter-server")
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	// go test repeats an old result when nothing a test looked at has changed, and
	// it doesn't know what the build looks at.
	filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		os.Stat(path)
		return nil
	})
	out, err := exec.Command("go", "build", "-o", program, "../..").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("building the server: %v\n%s", err, out)
	}
	return program, nil
})

var program string

func TestMain(m *testing.M) {
	code := m.Run()
	if program != "" {
		os.RemoveAll(filepath.Dir(program))
	}
	os.Exit(code)
}

// server is a running gutter-server with its own data folder.
type server struct {
	url  string
	data string
	cmd  *exec.Cmd
	log  *output
}

// output is what a server said: all of it, or the end when it is a lot.
type output struct {
	mu    sync.Mutex
	said  []byte
	total atomic.Int64
}

func (o *output) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.total.Add(int64(len(b)))
	if o.said = append(o.said, b...); len(o.said) > 32<<20 {
		o.said = append([]byte(nil), o.said[len(o.said)-1<<20:]...)
	}
	return len(b), nil
}

func (o *output) Bytes() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]byte(nil), o.said...)
}

func (o *output) String() string { return string(o.Bytes()) }

// start runs the server on these comics folders, with its library in data.
func start(t *testing.T, data string, folders ...string) *server {
	t.Helper()
	path, err := build()
	if err != nil {
		t.Fatal(err)
	}
	return run(t, path, data, nil, folders...)
}

// run is start for any server program, with more settings.
func run(t *testing.T, path, data string, more map[string]any, folders ...string) *server {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	settings := map[string]any{
		"port":               port,
		"comic_dirs":         folders,
		"db_path":            filepath.Join(data, "gutter.db"),
		"cover_dir":          filepath.Join(data, "covers"),
		"writeback_disabled": true,
	}
	maps.Copy(settings, more)
	config, _ := json.Marshal(settings) // which is YAML too
	configPath := filepath.Join(data, "config.yaml")
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{url: fmt.Sprintf("http://127.0.0.1:%d", port), data: data, log: &output{}}
	s.cmd = exec.Command(path, "-config", configPath)
	s.cmd.Dir = data
	s.cmd.Env = append(os.Environ(), "GUTTER_AUTH=off")
	s.cmd.Stdout, s.cmd.Stderr = s.log, s.log
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.stop(t)
		if t.Failed() {
			lines := s.log.Bytes()
			t.Logf("the end of the server's log:\n%s", lines[max(0, len(lines)-8000):])
		}
	})
	for range 200 {
		if res, err := http.Get(s.url + "/healthz"); err == nil {
			res.Body.Close()
			if res.Header.Get("Retry-After") == "" { // else it is still starting
				return s
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the server didn't start")
	return nil
}

// stop ends the server the way a Mac or Docker does.
func (s *server) stop(t *testing.T) {
	t.Helper()
	if s.cmd.ProcessState != nil {
		return
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	late := time.AfterFunc(20*time.Second, func() {
		t.Error("the server didn't stop within 20 seconds")
		s.cmd.Process.Kill()
	})
	s.cmd.Wait()
	late.Stop()
}

// ask gets path, and says what came.
func (s *server) ask(t *testing.T, path string) (status int, kind string, body []byte) {
	t.Helper()
	res, err := http.Get(s.url + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer res.Body.Close()
	body, err = io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return res.StatusCode, res.Header.Get("Content-Type"), body
}

// get reads the JSON at path into to.
func (s *server) get(t *testing.T, path string, to any) {
	t.Helper()
	status, _, body := s.ask(t, path)
	if status != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, status, body)
	}
	if err := json.Unmarshal(body, to); err != nil {
		t.Fatalf("GET %s: %v in %s", path, err, body)
	}
}

type scanStatus struct {
	IsScanning      bool      `json:"is_scanning"`
	PipelineRunning bool      `json:"pipeline_running"`
	LastScanAt      time.Time `json:"last_scan_at"`
	LastScanError   string    `json:"last_scan_error"`
	StillCopying    int       `json:"still_copying"`
	Found           *struct {
		NewIssues     int `json:"new_issues"`
		RemovedIssues int `json:"removed_issues"`
		NewSeries     int `json:"new_series"`
		RemovedSeries int `json:"removed_series"`
	} `json:"found"`
}

// scan scans the library and waits until all of it is done.
func (s *server) scan(t *testing.T, limit time.Duration) scanStatus {
	t.Helper()
	var before, st scanStatus
	s.settle(t, limit, func(st scanStatus) bool { before = st; return !st.IsScanning && !st.PipelineRunning })
	// The first scan says it is done a moment before another can start, and the
	// server passes over one asked for in that moment. So ask until one has begun.
	var asked time.Time
	s.settle(t, limit, func(now scanStatus) bool {
		st = now
		if !now.IsScanning && !now.LastScanAt.After(before.LastScanAt) && time.Since(asked) > 2*time.Second {
			res, err := http.Post(s.url+"/library/refresh", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			asked = time.Now()
		}
		return !now.IsScanning && !now.PipelineRunning && now.LastScanAt.After(before.LastScanAt)
	})
	if st.LastScanError != "" {
		t.Fatalf("the scan failed: %s", st.LastScanError)
	}
	return st
}

func (s *server) settle(t *testing.T, limit time.Duration, done func(scanStatus) bool) {
	t.Helper()
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		var st scanStatus
		s.get(t, "/library/refresh/status", &st)
		if done(st) {
			return
		}
	}
	t.Fatalf("the scan wasn't done within %v", limit)
}

type issue struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Number   string `json:"number"`
	Series   string `json:"-"`
	SeriesID string `json:"-"`
	CoverURL string `json:"cover_url"`
}

// library is every issue the server lists.
func (s *server) library(t *testing.T) (issues []issue) {
	t.Helper()
	var all []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	s.get(t, "/library", &all)
	for _, sr := range all {
		var detail struct {
			Issues []issue `json:"issues"`
		}
		s.get(t, "/library/"+url.PathEscape(sr.ID), &detail)
		for _, is := range detail.Issues {
			is.Series, is.SeriesID = sr.Name, sr.ID
			issues = append(issues, is)
		}
	}
	return issues
}

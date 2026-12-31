package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// logBuffer is what a running program says, read while it goes on.
type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// liveServer is the real program as the Mac app starts it, on any system.
type liveServer struct {
	t         *testing.T
	base, dir string
	out       *logBuffer
	pid       int
}

func startLive(t *testing.T, key string, folders ...string) *liveServer {
	t.Helper()
	return startLiveIn(t, t.TempDir(), key, nil, folders...)
}

func startLiveIn(t *testing.T, dir, key string, env []string, folders ...string) *liveServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	s := &liveServer{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port), dir: dir, out: &logBuffer{}}
	cfg := filepath.Join(dir, "config.yaml")
	os.WriteFile(cfg, []byte(fmt.Sprintf("port: %d\ndb_path: %s\ncover_dir: %s\nwriteback_disabled: true\n",
		port, filepath.Join(dir, "gutter.db"), filepath.Join(dir, "covers"))), 0o600)
	args := []string{"-config", cfg}
	for _, b := range s.bookmarks(folders) {
		args = append(args, "-bookmark", b)
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "GUTTER_") }),
		"GUTTER_TEST_RUN_SERVER=1", "GUTTER_AUTH=off", "LCS_APP_KEY="+key)
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdout, cmd.Stderr = s.out, s.out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s.pid = cmd.Process.Pid
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		if t.Failed() {
			t.Log(s.out)
		}
	})
	s.until("it to start", func() bool { code, _ := s.get("/library"); return code == 200 })
	return s
}

func (s *liveServer) bookmarks(folders []string) (files []string) {
	for i, f := range folders {
		file := filepath.Join(s.dir, fmt.Sprintf("bookmark-%d-%d", time.Now().UnixNano(), i))
		os.WriteFile(file, []byte(f), 0o600)
		files = append(files, file)
	}
	return files
}

func (s *liveServer) get(path string) (int, string) {
	res, err := http.Get(s.base + path)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (s *liveServer) use(key string, change map[string]any) int {
	body, _ := json.Marshal(change)
	req, _ := http.NewRequest("PUT", s.base+"/library/folders", bytes.NewReader(body))
	req.Header.Set("X-LCS-App-Key", key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func (s *liveServer) until(what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(30 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("waited too long for %s", what)
		}
	}
}

func (s *liveServer) lists(name string) bool {
	_, body := s.get("/library")
	return strings.Contains(body, `"name":"`+name+`"`)
}

// comic writes a comic with one page, and fill bytes of what doesn't pack.
func comic(t *testing.T, path string, fill int) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, _ := zw.Create("001.jpg")
	jpeg.Encode(w, image.NewRGBA(image.Rect(0, 0, 60, 90)), nil)
	if fill > 0 {
		w, _ = zw.CreateHeader(&zip.FileHeader{Name: "extra.bin", Method: zip.Store})
		io.CopyN(w, rand.New(rand.NewSource(1)), int64(fill))
	}
	zw.Close()
}

func page(rel string) string { return "/comics/" + store.PathToID(rel) + "/pages/0" }

func TestADownloadGoesOnWhileAFolderIsAdded(t *testing.T) {
	a, b := filepath.Join(t.TempDir(), "A"), filepath.Join(t.TempDir(), "B")
	comic(t, filepath.Join(a, "Saga", "Saga 001.cbz"), 60<<20)
	comic(t, filepath.Join(b, "Bone", "Bone 001.cbz"), 0)
	s := startLive(t, "k", a)
	s.until("the first scan", func() bool { return s.lists("Saga") })

	res, err := http.Get(s.base + "/comics/" + store.PathToID("Saga/Saga 001.cbz") + "/download")
	if err != nil || res.StatusCode != 200 {
		t.Fatal(res, err)
	}
	defer res.Body.Close()
	first := make([]byte, 1<<20)
	if _, err := io.ReadFull(res.Body, first); err != nil {
		t.Fatal(err)
	}
	if code := s.use("k", map[string]any{"bookmarks": s.bookmarks([]string{a, b})}); code != 204 {
		t.Fatalf("adding a folder: %d", code)
	}
	s.until("the new folder's comics", func() bool { return s.lists("Bone") })
	n, err := io.Copy(io.Discard, res.Body)
	if want, _ := os.Stat(filepath.Join(a, "Saga", "Saga 001.cbz")); err != nil || n+int64(len(first)) != want.Size() {
		t.Errorf("the download ended after %d of %d bytes: %v", n+int64(len(first)), want.Size(), err)
	}

	// Taking it out, and an offline folder, need no restart either.
	if code := s.use("k", map[string]any{"bookmarks": s.bookmarks([]string{b}), "offline": []string{a}}); code != 204 {
		t.Fatalf("a folder that went offline: %d", code)
	}
	if code, _ := s.get(page("Saga/Saga 001.cbz")); code == 200 {
		t.Error("a page came from a folder that is offline")
	}
	s.until("a scan", func() bool {
		_, body := s.get("/library/refresh/status")
		return strings.Contains(body, `"is_scanning":false`)
	})
	if !s.lists("Saga") {
		t.Error("the series of an offline folder left")
	}
	if code := s.use("k", map[string]any{"bookmarks": s.bookmarks([]string{a})}); code != 204 {
		t.Fatalf("removing a folder: %d", code)
	}
	s.until("its series to leave", func() bool { return !s.lists("Bone") })
	if code, _ := s.get(page("Saga/Saga 001.cbz")); code != 200 {
		t.Errorf("a page of the folder that is back: %d", code)
	}
}

func TestARenamedFolderKeepsItsComicsOpen(t *testing.T) {
	top := t.TempDir()
	was, now, away := filepath.Join(top, "Comics"), filepath.Join(top, "My Comics"), filepath.Join(top, "Away")
	comic(t, filepath.Join(was, "Saga", "Saga 001.cbz"), 0)
	comic(t, filepath.Join(was, "Loose 001.cbz"), 0)
	s := startLive(t, "k", was)
	s.until("the first scan", func() bool { return s.lists("Saga") && s.lists("Loose") })
	id := store.PathToID("Saga/Saga 001.cbz")
	req, _ := http.NewRequest("PUT", s.base+"/reading/"+id, strings.NewReader(`{"current_page":0,"total_pages":1}`))
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 200 {
		t.Fatal(res, err)
	}
	if err := os.Rename(was, now); err != nil {
		t.Fatal(err)
	}
	// Never scanned, and offline: then the scan leaves what it doesn't know alone.
	if code := s.use("k", map[string]any{"bookmarks": s.bookmarks([]string{now}), "offline": []string{away},
		"moved": []map[string]string{{"from": was, "to": now}}}); code != 204 {
		t.Fatalf("the renamed folder: %d", code)
	}
	for range 2 {
		for _, rel := range []string{"Saga/Saga 001.cbz", "Loose 001.cbz"} {
			if code, body := s.get(page(rel)); code != 200 {
				t.Errorf("%s: %d %s", rel, code, body)
			}
		}
		if _, body := s.get("/library"); strings.Contains(body, `"folder_path":"`+was+"/") || !strings.Contains(body, now+"/Saga") {
			t.Errorf("the library still has the old path: %s", body)
		}
		s.until("the scan", func() bool {
			_, body := s.get("/library/refresh/status")
			return strings.Contains(body, `"is_scanning":false`)
		})
	}
	if _, body := s.get("/reading"); !strings.Contains(body, id) {
		if _, body = s.get("/sync"); !strings.Contains(body, id) {
			t.Errorf("the reading place is gone: %s", body)
		}
	}
}

// Renamed while LCS was closed.
func TestAFolderRenamedMeanwhileKeepsItsSeries(t *testing.T) {
	top, dir := t.TempDir(), t.TempDir()
	was, now := filepath.Join(top, "Comics"), filepath.Join(top, "My Comics")
	comic(t, filepath.Join(was, "Saga", "Saga 001.cbz"), 0)
	s := startLiveIn(t, dir, "k", nil, was)
	s.until("the first scan", func() bool { return s.lists("Saga") })
	proc, _ := os.FindProcess(s.pid)
	proc.Kill()
	s.until("it to stop", func() bool { code, _ := s.get("/library"); return code == 0 })
	if err := os.Rename(was, now); err != nil {
		t.Fatal(err)
	}
	moved, _ := json.Marshal(map[string]string{was: now, "/not/known": "/nor/this"})
	s = startLiveIn(t, dir, "k", []string{"LCS_MOVED=" + string(moved)}, now)
	if _, body := s.get("/library"); !strings.Contains(body, now+"/Saga") {
		t.Errorf("the library didn't follow: %s", body)
	}
	if code, body := s.get(page("Saga/Saga 001.cbz")); code != 200 {
		t.Errorf("a page: %d %s", code, body)
	}
}

func TestOnlyTheAppChangesTheFolders(t *testing.T) {
	a := filepath.Join(t.TempDir(), "A")
	comic(t, filepath.Join(a, "Saga", "Saga 001.cbz"), 0)
	s := startLive(t, "k", a)
	list := map[string]any{"bookmarks": s.bookmarks([]string{a})}
	for _, key := range []string{"", "wrong"} {
		if code := s.use(key, list); code != 403 {
			t.Errorf("with the key %q: %d", key, code)
		}
	}
	if code := s.use("k", map[string]any{"bookmarks": []string{filepath.Join(s.dir, "none")}}); code != 503 {
		t.Errorf("a bookmark that isn't there: %d", code)
	}
	if code := s.use("k", map[string]any{}); code != 503 {
		t.Errorf("no folders: %d", code)
	}
	if code := startLive(t, "", a).use("", list); code != 404 {
		t.Errorf("an LCS that got no key: %d", code)
	}
}

// Changing the folders in the middle of a scan, over and over, loses nothing.
func TestFoldersChangeWhileScanning(t *testing.T) {
	a, b := filepath.Join(t.TempDir(), "A"), filepath.Join(t.TempDir(), "B")
	for i := range 150 {
		comic(t, filepath.Join(a, fmt.Sprintf("Series %03d", i), "x 001.cbz"), 0)
	}
	comic(t, filepath.Join(b, "Bone", "Bone 001.cbz"), 0)
	s := startLive(t, "k", a)
	for i := range 12 {
		folders := []string{a}
		if i%2 == 0 {
			folders = append(folders, b)
		}
		if code := s.use("k", map[string]any{"bookmarks": s.bookmarks(folders)}); code != 204 {
			t.Fatalf("change %d: %d", i, code)
		}
		time.Sleep(time.Duration(i*7) * time.Millisecond)
	}
	s.until("all series", func() bool {
		_, body := s.get("/library/refresh/status")
		return strings.Contains(body, `"is_scanning":false`) && s.lists("Series 000") && s.lists("Series 149") && !s.lists("Bone")
	})
	if _, body := s.get("/library/refresh/status"); !strings.Contains(body, `"last_scan_error":""`) {
		t.Errorf("a stopped scan counts as failed: %s", body)
	}
	if !strings.Contains(s.out.String(), "scan stopped") {
		t.Error("no scan was going on, so this tried nothing")
	}
}

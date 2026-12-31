package server

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The answers that differ each time: only their kind is compared.
var guideVaries = map[string]bool{"updated_at": true, "server_time": true, "server_id": true}

// TestReaderAppsGuide does what docs/READER-APPS.md tells other apps to do, in
// its order, and compares the answers with the ones it shows.
func TestReaderAppsGuide(t *testing.T) {
	doc, err := os.ReadFile("../docs/READER-APPS.md")
	if err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t)
	srv.AuthOff, srv.Password, srv.GuestPassword = false, "the password", "for guests"
	srv.guesses = newGuessGuard()
	root := srv.ComicDirs[0]
	page := grainy(t, 1600, 2400)
	for i := range 2 {
		path := filepath.Join(root, "Saga", fmt.Sprintf("Saga %03d.cbz", i+1))
		os.MkdirAll(filepath.Dir(path), 0o755)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		for p := range 3 {
			w, _ := z.Create(fmt.Sprintf("%d.jpg", p))
			w.Write(page)
		}
		w, _ := z.Create("ComicInfo.xml")
		w.Write([]byte(`<ComicInfo><Series>Saga</Series><Writer>Brian K. Vaughan</Writer><Publisher>Image Comics</Publisher><Year>2012</Year></ComicInfo>`))
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	mustScan(t, srv, root)
	h := srv.NewRouter()
	do := func(method, path, body, password string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if password != "" {
			r.SetBasicAuth("anyname", password)
		}
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	blocks := regexp.MustCompile("(?s)```http ?(\\d*)\n(.*?)```\n(?:```json\n(.*?)```)?").FindAllStringSubmatch(string(doc), -1)
	if len(blocks) < 15 {
		t.Fatalf("%d examples", len(blocks))
	}
	answers := map[string]*httptest.ResponseRecorder{}
	for _, b := range blocks {
		first, body, _ := strings.Cut(b[2], "\n")
		method, path, _ := strings.Cut(first, " ")
		status := http.StatusOK
		if b[1] != "" {
			status, _ = strconv.Atoi(b[1])
		}
		w := do(method, path, body, "the password")
		answers[first] = w
		if w.Code != status {
			t.Errorf("%s: %d, want %d: %.200s", first, w.Code, status, w.Body)
			continue
		}
		if b[3] == "" {
			continue
		}
		var got, want any
		if err := json.Unmarshal([]byte(b[3]), &want); err != nil {
			t.Fatalf("%s: the guide's answer: %v", first, err)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v", first, err)
		}
		guideShows(t, first, "", got, want)
	}

	// What it says in words.
	const comic = "/comics/U2FnYS9TYWdhIDAwMS5jYno"
	if w := do("GET", "/healthz", "", ""); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "ok\n") || !strings.Contains(w.Body.String(), "\ncapabilities: ") {
		t.Errorf("healthz: %d %s", w.Code, w.Body)
	}
	for _, c := range []struct {
		method, path, body, password string
		status                       int
	}{
		{"GET", "/library", "", "", 401},
		{"GET", "/library", "", "wrong", 401},
		{"GET", "/library", "", "for guests", 200},
		{"GET", comic + "/pages/2", "", "for guests", 200},
		{"PUT", "/reading/U2FnYS9TYWdhIDAwMS5jYno", `{"current_page":1,"total_pages":3}`, "for guests", 405},
		{"GET", comic + "/pages/2", "", "the password", 200},
		{"GET", comic + "/pages/3", "", "the password", 404},
	} {
		if w := do(c.method, c.path, c.body, c.password); w.Code != c.status {
			t.Errorf("%s %s (%s): %d, want %d", c.method, c.path, c.password, w.Code, c.status)
		}
	}
	for _, path := range []string{comic + "/cover", comic + "/pages/0"} {
		w := answers["GET "+path]
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "image/") {
			t.Errorf("%s is %s", path, w.Header().Get("Content-Type"))
		}
		if again := do("GET", path, "", "the password", "If-None-Match", w.Header().Get("ETag")); again.Code != 304 || again.Body.Len() > 0 {
			t.Errorf("%s again: %d", path, again.Code)
		}
	}
	if cfg, _, err := image.DecodeConfig(answers["GET "+comic+"/pages/0?width=1000"].Body); err != nil || cfg.Width != 1000 || cfg.Height != 1500 {
		t.Errorf("the page 1000 wide is %+v, %v", cfg, err)
	}
	if w := do("GET", comic+"/download", "", "the password", "Range", "bytes=100-199"); w.Code != 206 || w.Body.Len() != 100 {
		t.Errorf("part of the file: %d, %d bytes", w.Code, w.Body.Len())
	}

	// Finished, and unread again.
	list := func(status string) string {
		return do("GET", "/library?status="+status, "", "the password").Body.String()
	}
	for i, id := range []string{"U2FnYS9TYWdhIDAwMS5jYno", "U2FnYS9TYWdhIDAwMi5jYno"} {
		do("PUT", "/reading/"+id, `{"current_page":3,"total_pages":3}`, "the password")
		if status := []string{"in_progress", "completed"}[i]; !strings.Contains(list(status), `"saga"`) {
			t.Errorf("the series isn't %s", status)
		}
	}
	// Nothing changed since the server's own time.
	var sync struct {
		ServerTime int64    `json:"server_time"`
		SeriesIDs  []string `json:"series_ids"`
	}
	if _, err := srv.Store.DB().Exec(`UPDATE series SET updated_at = datetime('now', '-1 hour')`); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(do("GET", "/sync?since=0", "", "the password").Body.Bytes(), &sync)
	w := do("GET", fmt.Sprintf("/sync?since=%d", sync.ServerTime), "", "the password")
	if s := w.Body.String(); !strings.Contains(s, `"series":[]`) || !strings.Contains(s, `"series_ids":["saga"]`) {
		t.Errorf("a sync with no news: %.300s", s)
	}
}

// guideShows checks that got has everything that want has. Lists in the guide
// can be shorter, and so can what an object has.
func guideShows(t *testing.T, where, key string, got, want any) {
	t.Helper()
	switch want := want.(type) {
	case map[string]any:
		g, _ := got.(map[string]any)
		for k, v := range want {
			if _, ok := g[k]; !ok {
				t.Errorf("%s: no %s", where, k)
				continue
			}
			guideShows(t, where+" "+k, k, g[k], v)
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) < len(want) || len(want) == 0 && len(g) > 0 {
			t.Errorf("%s: %v, want %v", where, got, want)
			return
		}
		for i, v := range want {
			guideShows(t, fmt.Sprintf("%s %d", where, i), key, g[i], v)
		}
	default:
		if guideVaries[key] && got != nil && fmt.Sprintf("%T", got) == fmt.Sprintf("%T", want) {
			return
		}
		if got != want {
			t.Errorf("%s: %v, want %v", where, got, want)
		}
	}
}

package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/rthaines211/gutter-server/store"
)

// realServer is this program run as the server, on a library made for the test.
type realServer struct {
	t       *testing.T
	dir     string // everything is in here
	comics  string
	port    int
	env     []string
	cmd     *exec.Cmd
	out     *lockedBuffer
	exited  chan struct{}
	client  http.Client
	stopped bool
}

// longScan is more than any scan here takes. With the race checker and other tests
// beside it, one of damaged comics took a minute.
const longScan = 3 * time.Minute

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// shorten forgets all but the last n bytes.
func (l *lockedBuffer) shorten(n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b.Next(max(0, l.b.Len()-n))
}

func newRealServer(t *testing.T, env ...string) *realServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &realServer{t: t, dir: t.TempDir(), port: l.Addr().(*net.TCPAddr).Port, env: env, client: http.Client{Timeout: 30 * time.Second}}
	l.Close()
	s.comics = filepath.Join(s.dir, "Comics")
	if err := os.Mkdir(s.comics, 0o755); err != nil {
		t.Fatal(err)
	}
	s.write("config.yaml", fmt.Appendf(nil, "port: %d\ncomic_dirs: [%q]\ndb_path: %q\ncover_dir: %q\nscan_interval: \"off\"\n",
		s.port, s.comics, s.path("gutter.db"), s.path("covers")))
	t.Cleanup(func() {
		if s.cmd != nil {
			s.kill()
		}
	})
	return s
}

func (s *realServer) path(name string) string { return filepath.Join(s.dir, name) }

func (s *realServer) write(name string, data []byte) {
	s.t.Helper()
	p := s.path(name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	// In one step, so that a scan never finds half of it.
	if err := os.WriteFile(p+".part", data, 0o644); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Rename(p+".part", p); err != nil {
		s.t.Fatal(err)
	}
}

func (s *realServer) start() {
	s.t.Helper()
	s.out = &lockedBuffer{}
	s.cmd = exec.Command(os.Args[0], "-config", s.path("config.yaml"))
	// None of this machine's GUTTER_* settings: they could name a real library.
	s.cmd.Env = append(slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "GUTTER_") }),
		append([]string{"GUTTER_TEST_RUN_SERVER=1", "GUTTER_AUTH=off"}, s.env...)...)
	s.cmd.Stdout, s.cmd.Stderr = s.out, s.out
	if err := s.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	s.exited = make(chan struct{})
	go func(cmd *exec.Cmd, exited chan struct{}) { cmd.Wait(); close(exited) }(s.cmd, s.exited)
}

func (s *realServer) kill() {
	s.cmd.Process.Kill()
	<-s.exited
	s.cmd = nil
}

func (s *realServer) ready() {
	s.t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if code, _ := s.ask("GET", "/healthz", ""); code == 200 {
			return
		}
		select {
		case <-s.exited:
			s.t.Fatalf("the server ended:\n%s", s.out)
		default:
		}
		if time.Now().After(end) {
			s.t.Fatalf("the server doesn't answer:\n%s", s.out)
		}
	}
}

func (s *realServer) ask(method, path, body string) (int, []byte) {
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", s.port, path), strings.NewReader(body))
	if err != nil {
		return 0, nil
	}
	res, err := s.client.Do(req)
	if err != nil {
		return 0, nil
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return 0, nil
	}
	return res.StatusCode, b
}

// scan scans the library and waits for the end.
func (s *realServer) scan() {
	s.t.Helper()
	var st struct {
		Scanning bool   `json:"is_scanning"`
		LastScan string `json:"last_scan_at"`
		Failure  string `json:"last_scan_error"`
	}
	status := func() string {
		_, b := s.ask("GET", "/library/refresh/status", "")
		if err := json.Unmarshal(b, &st); err != nil {
			s.t.Fatalf("status: %v: %s", err, b)
		}
		return st.LastScan
	}
	idle := func() {
		for end := time.Now().Add(longScan); status() != "" && st.Scanning || st.Scanning; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				s.t.Fatalf("a scan doesn't end:\n%s", s.out)
			}
		}
	}
	end := time.Now().Add(longScan)
	for ; ; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("no scan ended:\n%s", s.out)
		}
		idle()
		before := s.out.String()
		if code, b := s.ask("POST", "/library/refresh", ""); code == http.StatusConflict {
			continue
		} else if code >= 300 {
			s.t.Fatalf("refresh: %d %s", code, b)
		}
		since := ""
		for !strings.Contains(since, "scheduled scan complete") && !strings.Contains(since, "already running, skipped") && time.Now().Before(end) {
			time.Sleep(20 * time.Millisecond)
			since = strings.TrimPrefix(s.out.String(), before)
			if strings.Contains(since, "scan failed") {
				s.t.Fatalf("a scan failed:\n%s", s.out)
			}
		}
		idle()
		// A scan of one series, or one on the clock, was on: that isn't this one.
		if strings.Contains(since, "scheduled scan complete") && !strings.Contains(s.out.String()[len(before):], "already running, skipped") {
			return
		}
	}
}

// comicPage is a page that is told from every other by its bytes.
func comicPage(n int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 60, 90))
	for y := range 90 {
		for x := range 60 {
			img.Set(x, y, color.RGBA{uint8(n), uint8(n >> 8), uint8(x * y), 255})
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	return fmt.Appendf(b.Bytes(), "page %d", n)
}

func zipComic(pages ...[]byte) []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for i, p := range pages {
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%03d.jpg", i)}) // as it is, not packed
		w.Write(p)
	}
	zw.Close()
	return b.Bytes()
}

func tarComic(pages ...[]byte) []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for i, p := range pages {
		tw.WriteHeader(&tar.Header{Name: fmt.Sprintf("%03d.jpg", i), Mode: 0o644, Size: int64(len(p)), ModTime: time.Unix(1, 0)})
		tw.Write(p)
	}
	tw.Close()
	return b.Bytes()
}

// The server is stopped by force again and again, while it starts, scans, saves
// reading places, collections and settings, writes details into comics and turns
// CBTs into CBZs. Whatever it said was saved is there afterwards, and every comic
// is whole and listed once.
//
// LCS_STOPS sets how often, LCS_STOPS_SEED repeats a run.
func TestForcedStops(t *testing.T) {
	stops, seed := 25, uint64(time.Now().UnixNano())
	if testing.Short() {
		stops = 5
	}
	if n, err := strconv.Atoi(os.Getenv("LCS_STOPS")); err == nil {
		stops = n
	}
	if n, err := strconv.ParseUint(os.Getenv("LCS_STOPS_SEED"), 10, 64); err == nil {
		seed = n
	}
	t.Logf("LCS_STOPS_SEED=%d", seed)
	rnd := rand.New(rand.NewPCG(seed, 1))

	s := newRealServer(t, "GUTTER_WRITEBACK=true")
	type comic struct {
		series, stem string
		page         int // the number of its first page; the next is one more
	}
	var comics []comic
	add := func(series int) {
		n := len(comics)
		c := comic{fmt.Sprintf("Series %02d", series), fmt.Sprintf("Series %02d %03d", series, n), 2 * n}
		data, ext := zipComic(comicPage(c.page), comicPage(c.page+1)), ".cbz"
		if n%4 == 3 {
			data, ext = tarComic(comicPage(c.page), comicPage(c.page+1)), ".cbt"
		}
		s.write(filepath.Join("Comics", c.series, c.stem+ext), data)
		comics = append(comics, c)
	}
	for i := range 40 {
		add(i % 10)
	}
	// What the server said it had saved, and what it was asked since without an
	// answer: each of those may be saved too, also when a later one never arrived.
	type saved struct {
		said  int
		asked []int
	}
	may := func(of *saved, fits func(n int) bool) bool {
		return fits(of.said) || slices.ContainsFunc(of.asked, fits)
	}
	places := map[string]*saved{} // by comic
	titles := map[string]*saved{}
	schedule := &saved{said: -1}
	intervals := []string{"off", "6h0m0s", "24h0m0s", "1h0m0s"}
	var made []string // collections
	turn := 0

	idOf := func(c comic) string { return store.PathToID(c.series + "/" + c.stem + ".cbz") }
	work := func(stop chan struct{}, busy *sync.WaitGroup, mu *sync.Mutex) {
		do := func(f func(r *rand.Rand)) {
			r := rand.New(rand.NewPCG(rnd.Uint64(), 2))
			busy.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
						f(r)
					}
				}
			})
		}
		put := func(of *saved, method, path string, body func(n int) string) {
			mu.Lock()
			turn++
			n := turn
			of.asked = append(of.asked, n)
			mu.Unlock()
			if code, _ := s.ask(method, path, body(n)); code/100 == 2 {
				mu.Lock()
				of.said, of.asked = n, nil
				mu.Unlock()
			} else {
				time.Sleep(time.Millisecond)
			}
		}
		one := func(m map[string]*saved, r *rand.Rand, few bool) (comic, *saved) {
			mu.Lock()
			defer mu.Unlock()
			for {
				i := r.IntN(len(comics))
				if limit := 16; few && i >= limit { // writing each takes half a second
					i %= limit
				}
				if i%4 == 3 { // their ids change when they become CBZs
					continue
				}
				c := comics[i]
				if m[c.stem] == nil {
					m[c.stem] = &saved{}
				}
				return c, m[c.stem]
			}
		}
		do(func(r *rand.Rand) {
			c, of := one(places, r, false)
			put(of, "PUT", "/reading/"+idOf(c), func(n int) string { return fmt.Sprintf(`{"current_page": %d, "total_pages": 1000000}`, n) })
		})
		do(func(r *rand.Rand) {
			c, of := one(titles, r, true)
			put(of, "PATCH", "/comics/"+idOf(c)+"/metadata", func(n int) string { return fmt.Sprintf(`{"title": "Title %d"}`, n) })
			time.Sleep(5 * time.Millisecond)
		})
		do(func(r *rand.Rand) { // a CBT gets details too, which turns it into a CBZ
			mu.Lock()
			c := comics[r.IntN(8)*4+3]
			mu.Unlock()
			s.ask("PATCH", "/comics/"+store.PathToID(c.series+"/"+c.stem+".cbt")+"/metadata", `{"writer": "Someone"}`)
			time.Sleep(20 * time.Millisecond)
		})
		do(func(r *rand.Rand) {
			put(schedule, "PUT", "/admin/scan/schedule", func(n int) string { return fmt.Sprintf(`{"interval": %q}`, intervals[n%4]) })
			time.Sleep(3 * time.Millisecond)
		})
		do(func(r *rand.Rand) {
			mu.Lock()
			turn++
			name := fmt.Sprintf("Shelf %d", turn)
			mu.Unlock()
			if code, _ := s.ask("POST", "/collections", fmt.Sprintf(`{"name": %q}`, name)); code/100 == 2 {
				mu.Lock()
				made = append(made, name)
				mu.Unlock()
			}
			time.Sleep(20 * time.Millisecond)
		})
		do(func(r *rand.Rand) {
			s.ask("POST", "/library/refresh", "")
			time.Sleep(30 * time.Millisecond)
		})
	}

	// check looks at the files after a stop, with nothing running.
	check := func(when string) {
		t.Helper()
		db, err := sql.Open("sqlite3", s.path("gutter.db")+"?_busy_timeout=5000")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var said string
		if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&said); err != nil || said != "ok" {
			t.Fatalf("%s: the library file: %v %s", when, err, said)
		}
		var astray int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&astray); err != nil || astray > 0 {
			t.Fatalf("%s: %v, %d rows that belong to nothing", when, err, astray)
		}
		for _, c := range comics {
			if p := places[c.stem]; p != nil && p.said > 0 {
				var page int
				err := db.QueryRow(`SELECT current_page FROM reading_progress WHERE comic_id = ?`, idOf(c)).Scan(&page)
				if err == nil && page == 1 {
					continue // these comics have two pages, and a place past the end becomes the last one
				}
				if err != nil || !may(p, func(n int) bool { return n == page }) {
					t.Fatalf("%s: place in %s: %v, page %d, saved %d, asked since %v", when, c.stem, err, page, p.said, p.asked)
				}
				p.said = page
			}
			if p := titles[c.stem]; p != nil && p.said > 0 {
				var title string
				err := db.QueryRow(`SELECT title FROM issue_enrichment WHERE issue_id = ?`, idOf(c)).Scan(&title)
				n, _ := strconv.Atoi(strings.TrimPrefix(title, "Title "))
				if err != nil || !may(p, func(m int) bool { return m == n }) {
					t.Fatalf("%s: title of %s: %v, %q, saved %d, asked since %v", when, c.stem, err, title, p.said, p.asked)
				}
				p.said = n
			}
		}
		for _, name := range made {
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM collections WHERE name = ?`, name).Scan(&n); err != nil || n != 1 {
				t.Fatalf("%s: collection %s: %v, there %d times", when, name, err, n)
			}
		}
		var cfg struct {
			Port     int    `yaml:"port"`
			Interval string `yaml:"scan_interval"`
		}
		data, _ := os.ReadFile(s.path("config.yaml"))
		if err := yaml.Unmarshal(data, &cfg); err != nil || cfg.Port != s.port {
			t.Fatalf("%s: settings: %v\n%s", when, err, data)
		}
		if schedule.said >= 0 && !may(schedule, func(n int) bool { return intervals[n%4] == cfg.Interval }) {
			t.Fatalf("%s: schedule %q, saved %q, asked since %v", when, cfg.Interval, intervals[schedule.said%4], schedule.asked)
		}
	}

	// settle lets the server finish what it was at, and looks at every comic.
	settle := func(when string, written bool) {
		t.Helper()
		s.start()
		s.ready()
		s.scan()
		db, err := sql.Open("sqlite3", s.path("gutter.db")+"?_busy_timeout=5000")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for end := time.Now().Add(2 * time.Minute); written; time.Sleep(20 * time.Millisecond) {
			var left int
			if err := db.QueryRow(`SELECT COUNT(*) FROM metadata_writeback WHERE status IN ('pending', 'running', 'in_progress')`).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if left == 0 {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s: %d comics still wait for their details:\n%s", when, left, s.out)
			}
		}
		s.scan()
		listed := map[string][]string{} // stem -> ids
		rows, err := db.Query(`SELECT id, filename FROM issues`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				t.Fatal(err)
			}
			stem := strings.TrimSuffix(name, filepath.Ext(name))
			listed[stem] = append(listed[stem], id)
		}
		if len(listed) != len(comics) {
			t.Errorf("%s: %d comics listed, want %d: %v", when, len(listed), len(comics), slices.Sorted(maps.Keys(listed)))
		}
		for _, c := range comics {
			ids := listed[c.stem]
			if len(ids) != 1 {
				t.Fatalf("%s: %s is listed %d times", when, c.stem, len(ids))
			}
			for p := range 2 {
				if code, b := s.ask("GET", fmt.Sprintf("/comics/%s/pages/%d", ids[0], p), ""); code != 200 || !bytes.Equal(b, comicPage(c.page+p)) {
					t.Fatalf("%s: page %d of %s: %d, %d bytes", when, p, c.stem, code, len(b))
				}
			}
			if code, b := s.ask("GET", "/comics/"+ids[0]+"/cover", ""); code != 200 {
				t.Fatalf("%s: cover of %s: %d %s", when, c.stem, code, b)
			} else if _, err := jpeg.Decode(bytes.NewReader(b)); err != nil {
				t.Fatalf("%s: cover of %s: %v", when, c.stem, err)
			}
		}
		s.kill()
		check(when)
	}

	settle("at first", true)
	for i := range stops {
		when := fmt.Sprintf("stop %d", i+1)
		s.start()
		if rnd.IntN(4) == 0 { // while it starts
			time.Sleep(time.Duration(rnd.IntN(150)) * time.Millisecond)
			s.kill()
			check(when)
			continue
		}
		s.ready()
		var mu sync.Mutex
		var busy sync.WaitGroup
		stop := make(chan struct{})
		work(stop, &busy, &mu)
		time.Sleep(time.Duration(20+rnd.IntN(300)) * time.Millisecond)
		mu.Lock()
		add(rnd.IntN(10))
		mu.Unlock()
		time.Sleep(time.Duration(rnd.IntN(200)) * time.Millisecond)
		s.kill()
		close(stop)
		busy.Wait()
		if strings.Contains(s.out.String(), "panic:") {
			t.Fatalf("%s:\n%s", when, s.out)
		}
		check(when)
		if (i+1)%20 == 0 {
			settle(when, false)
		}
	}
	settle("at last", true)
	cbts := 0
	for i, c := range comics {
		if _, err := os.Stat(filepath.Join(s.comics, c.series, c.stem+".cbt")); err == nil && i%4 == 3 {
			cbts++
		}
	}
	t.Logf("%d stops, %d comics, %d places, %d titles, %d collections, %d of %d CBTs became CBZs", stops, len(comics), len(places), len(titles), len(made), len(comics)/4-cbts, len(comics)/4)
}

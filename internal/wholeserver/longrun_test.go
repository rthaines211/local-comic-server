//go:build linux

package wholeserver

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/internal/testvine"
)

// Two long runs, by hand: docs/LONG-RUNS.md has what they showed.
//
//	LCS_MONTH=30 go test ./internal/wholeserver -run TestAMonth -v -timeout 0
//	LCS_READ_FOR=3h go test ./internal/wholeserver -run TestReadingWithoutAPause -v -timeout 0
//
// LCS_REPORT names a folder for what was measured, as a CSV.

var drawn = map[[3]int][]byte{}

// bigPage is a page as large as a scan is. A dozen are drawn, and a remark in the
// file makes no two the same.
func bigPage(n, w, h int) []byte {
	b, ok := drawn[[3]int{n % 12, w, h}]
	if !ok {
		b = drawPage(n%12, w, h)
		drawn[[3]int{n % 12, w, h}] = b
	}
	remark := fmt.Appendf([]byte{0xff, 0xfe, 0, 12}, "%010d", n)
	return slices.Concat(b[:2], remark, b[2:])
}

func drawPage(n, w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(uint64(n), 1))
	shades := [16]color.RGBA{}
	for i := range shades {
		shades[i] = color.RGBA{uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256)), 255}
	}
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, shades[(x/40+y/50*3)%16])
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, &jpeg.Options{Quality: 80})
	return b.Bytes()
}

// measure is what the server holds at a moment.
type measure struct {
	at                  string
	memory, most        int // MB
	files, threads      int
	library, data, logs int64            // KB: gutter.db, its folder without that, what it said
	folders             map[string]int64 // the KB of data, by folder
}

func (s *server) measure(at string) measure {
	m := measure{at: at, folders: map[string]int64{}}
	m.logs = s.log.total.Load() >> 10
	proc := fmt.Sprintf("/proc/%d/", s.cmd.Process.Pid)
	status, _ := os.ReadFile(proc + "status")
	for line := range strings.Lines(string(status)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.Atoi(f[1])
		switch f[0] {
		case "VmRSS:":
			m.memory = n >> 10
		case "VmHWM:":
			m.most = n >> 10
		case "Threads:":
			m.threads = n
		}
	}
	open, _ := os.ReadDir(proc + "fd")
	m.files = len(open)
	filepath.WalkDir(s.data, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				if strings.HasPrefix(d.Name(), "gutter.db") {
					m.library += fi.Size() >> 10
				} else {
					m.data += fi.Size() >> 10
					rel, _ := filepath.Rel(s.data, filepath.Dir(path))
					parts := strings.Split(rel, string(filepath.Separator))
					m.folders[strings.Join(parts[:min(2, len(parts))], "/")] += fi.Size() >> 10
				}
			}
		}
		return nil
	})
	return m
}

func saveMeasures(t *testing.T, name string, all []measure) {
	t.Helper()
	dir := os.Getenv("LCS_REPORT")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.Write([]string{"at", "memory_mb", "most_mb", "open_files", "threads", "library_kb", "data_kb", "log_kb"})
	for _, m := range all {
		w.Write([]string{m.at, fmt.Sprint(m.memory), fmt.Sprint(m.most), fmt.Sprint(m.files), fmt.Sprint(m.threads),
			fmt.Sprint(m.library), fmt.Sprint(m.data), fmt.Sprint(m.logs)})
	}
	w.Flush()
}

// level fails when what is held in the last third is above the third before it.
// The first third is the server warming up.
func level(t *testing.T, what string, all []measure, spare int, of func(measure) int) {
	t.Helper()
	third := len(all) / 3
	middle := func(ms []measure) int {
		var v []int
		for _, m := range ms {
			v = append(v, of(m))
		}
		slices.Sort(v)
		return v[len(v)/2]
	}
	then, now := middle(all[third:2*third]), middle(all[2*third:])
	t.Logf("%s: %d, then %d", what, then, now)
	if now > then+spare {
		t.Errorf("%s keeps growing: %d, then %d", what, then, now)
	}
}

// reader is a device that someone reads on.
type reader struct {
	t      *testing.T
	s      *server
	name   string
	client http.Client
	since  int64
	random *rand.Rand
	asked  *atomic.Int64
}

func (r *reader) do(method, path string, body any) []byte {
	var in io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		in = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, r.s.url+path, in)
	req.Header.Set("X-Device-ID", r.name)
	req.Header.Set("X-Device-Name", r.name)
	res, err := r.client.Do(req)
	if err != nil {
		r.t.Errorf("%s: %s %s: %v", r.name, method, path, err)
		return nil
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	r.asked.Add(1)
	// 404: a comic that was taken away or renamed since this device last looked.
	if err != nil || res.StatusCode >= 400 && res.StatusCode != 404 && res.StatusCode != 409 {
		r.t.Errorf("%s: %s %s: %d %v %.200s", r.name, method, path, res.StatusCode, err, out)
	}
	if res.StatusCode >= 400 {
		return nil
	}
	return out
}

func (r *reader) sync() {
	var got struct {
		ServerTime int64 `json:"server_time"`
	}
	json.Unmarshal(r.do("GET", fmt.Sprintf("/sync?since=%d", r.since), nil), &got)
	r.since = got.ServerTime
}

// read reads one comic from its first page to its last, at time now.
func (r *reader) read(comic issue, now func() time.Time) {
	var info struct {
		Pages int `json:"page_count"`
	}
	json.Unmarshal(r.do("GET", "/comics/"+comic.ID+"/info", nil), &info)
	r.do("GET", "/comics/"+comic.ID+"/manifest", nil)
	r.do("GET", "/comics/"+comic.ID+"/cover", nil)
	began := now()
	for n := range info.Pages {
		r.do("GET", fmt.Sprintf("/comics/%s/pages/%d", comic.ID, n), nil)
		if n%3 == 0 {
			r.do("GET", fmt.Sprintf("/comics/%s/pages/%d/thumbnail", comic.ID, n), nil)
		}
		r.do("PUT", "/reading/"+comic.ID, m{"current_page": n + 1, "total_pages": info.Pages, "read_at": now().UnixMilli()})
	}
	if info.Pages > 0 {
		r.do("POST", "/reading/sessions", m{"comic_id": comic.ID, "series_id": comic.SeriesID,
			"started_at": began.UTC().Format(time.RFC3339), "pages_read": info.Pages, "duration_s": 600})
	}
}

// fastServer builds the server with a clock that runs speed times as fast from
// now on: its hourly scans, nightly copies and everything else that goes by the
// time of day. How long a request may take stays real. It asks vine and not
// ComicVine.
func fastServer(t *testing.T, speed int, vine string) (program string, env []string, now func() time.Time) {
	t.Helper()
	dir := t.TempDir()
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	replaced := map[string]string{}
	change := func(path, was, now string) {
		t.Helper()
		path, _ = filepath.Abs(path)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(b), was) != 1 {
			t.Fatalf("%s has no %q, or more than one: this test has to follow", path, was)
		}
		to := filepath.Join(dir, fmt.Sprintf("%d_%s", len(replaced), filepath.Base(path)))
		os.WriteFile(to, []byte(strings.Replace(string(b), was, now, 1)), 0o600)
		replaced[path] = to
	}
	fast := fmt.Sprintf(`func Now() Time {
	sec, nsec, mono := runtimeNow()
	if began, late := int64(%d), int64(0); sec > began {
		late = ((sec-began)*1e9 + int64(nsec)) * %d
		sec, nsec = began+late/1e9, int32(late%%1e9)
	}
`, began.Unix(), speed)
	change(filepath.Join(strings.TrimSpace(string(goroot)), "src/time/time.go"), "func Now() Time {\n\tsec, nsec, mono := runtimeNow()\n", fast)
	hour := time.Hour / time.Duration(speed)
	sleep := fmt.Sprintf("time.Duration(%d)", hour)
	change("../../store/backup.go", "time.Sleep(time.Hour)", "time.Sleep("+sleep+")")
	change("../../server/admin/scheduler.go", "const lookEvery = 15 * time.Second", "const lookEvery = 50 * time.Millisecond")
	change("../../server/reading_copy.go", "readingCopyLook  = 10 * time.Minute", "readingCopyLook = "+sleep)
	// Small enough for a month of reading to reach it.
	change("../../server/preview_limit.go", "pagePreviewsMax int64 = 500 << 20", "pagePreviewsMax int64 = 5 << 20")
	change("../../comicvine/client.go", `"https://comicvine.gamespot.com/api"`, strconv.Quote(vine))
	overlay, _ := json.Marshal(m{"Replace": replaced})
	os.WriteFile(filepath.Join(dir, "overlay.json"), overlay, 0o600)
	program = filepath.Join(dir, "gutter-server")
	if out, err := exec.Command("go", "build", "-overlay", filepath.Join(dir, "overlay.json"), "-o", program, "../..").CombinedOutput(); err != nil {
		t.Fatalf("building it: %v\n%s", err, out)
	}

	// SQLite asks the system for the time, not Go.
	clock := filepath.Join(dir, "clock.c")
	os.WriteFile(clock, fmt.Appendf(nil, `#include <sys/time.h>
#include <time.h>
int gettimeofday(struct timeval *restrict tv, void *restrict tz) {
	struct timespec ts;
	clock_gettime(CLOCK_REALTIME, &ts);
	long long late = ((ts.tv_sec - %dLL) * 1000000LL + ts.tv_nsec / 1000) * %d;
	tv->tv_sec = %dLL + late / 1000000;
	tv->tv_usec = late %% 1000000;
	return 0;
}`, began.Unix(), speed, began.Unix()), 0o600)
	if out, err := exec.Command("cc", "-shared", "-fPIC", "-o", clock+".so", clock).CombinedOutput(); err != nil {
		t.Fatalf("building the clock: %v\n%s", err, out)
	}
	start := time.Unix(began.Unix(), 0)
	return program, []string{"LD_PRELOAD=" + clock + ".so"}, func() time.Time {
		return start.Add(time.Since(start) * time.Duration(speed))
	}
}

// A month in a home: three people read each evening, their devices ask all day,
// LCS scans each hour and copies its library each night, and comics come, go and
// get other names. What it holds has to stay level.
func TestAMonth(t *testing.T) {
	days, _ := strconv.Atoi(os.Getenv("LCS_MONTH"))
	if days < 6 {
		t.Skip("LCS_MONTH=30 runs it for thirty made-up days, 50 minutes")
	}
	const speed = 900 // an hour is 4 seconds
	site := &testvine.Site{}
	comics := t.TempDir()
	write := func(path string, n int) {
		t.Helper()
		full := filepath.Join(comics, path)
		os.MkdirAll(filepath.Dir(full), 0o755)
		var es []entry
		for p := range 8 {
			es = append(es, entry{fmt.Sprintf("%03d.jpg", p+1), bigPage(n*10+p, 800, 1200)})
		}
		if err := os.WriteFile(full+".part", zipped(t, es...), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Rename(full+".part", full)
	}
	const series, each = 120, 3
	name := func(n int) string { return fmt.Sprintf("Story of %s %d", []string{"Rain", "Fire", "Glass"}[n%3], n) }
	for n := range series {
		site.AddIssues(site.Add(name(n), 1990+n%30, each+5, "Made Up"), each+5)
		for i := range each {
			write(fmt.Sprintf("%s (%d)/%s %03d.cbz", name(n), 1990+n%30, name(n), i+1), n*100+i)
		}
	}
	vine := httptest.NewServer(site)
	defer vine.Close()
	program, env, now := fastServer(t, speed, vine.URL)
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		t.Setenv(k, v)
	}
	data := t.TempDir()
	s := run(t, program, data, m{"scan_interval": "1h", "comicvine_api_key": "k", "auto_pipeline": true}, comics)
	os.Unsetenv("LD_PRELOAD")
	s.settle(t, 5*time.Minute, func(st scanStatus) bool { return !st.IsScanning && !st.PipelineRunning && !st.LastScanAt.IsZero() })

	asked := &atomic.Int64{}
	var people []*reader
	for i, who := range []string{"iPad", "iPhone", "Kids"} {
		people = append(people, &reader{t: t, s: s, name: who, random: rand.New(rand.NewPCG(uint64(i), 7)), asked: asked})
	}
	rows := func() map[string]int {
		db := openRead(t, "file:"+filepath.Join(data, "gutter.db")+"?mode=ro&_busy_timeout=10000")
		defer db.Close()
		return rowCounts(t, db)
	}
	began := now()
	var all []measure
	counts := map[int]map[string]int{}
	for hour := range days * 24 {
		if wait := began.Add(time.Duration(hour) * time.Hour).Sub(now()); wait > 0 {
			time.Sleep(wait / speed)
		}
		day := hour / 24
		var done sync.WaitGroup
		for i, p := range people {
			done.Go(func() {
				p.sync()
				p.do("GET", "/library/refresh/status", nil)
				if h := hour % 24; h == 19+i || h == 21 {
					library := s.library(t)
					p.read(library[p.random.IntN(len(library))], now)
				}
				if hour%24 == 12 {
					p.do("GET", "/library", nil)
					p.do("GET", "/stats/summary", nil)
					p.do("GET", "/library/"+url.PathEscape(s.library(t)[p.random.IntN(300)].SeriesID)+"/cover", nil)
				}
			})
		}
		done.Wait()
		switch n := day % series; hour % 24 {
		case 9: // a new issue
			write(fmt.Sprintf("%s (%d)/%s %03d.cbz", name(n), 1990+n%30, name(n), each+1), 100000+day)
		case 10: // another name for one, and back the next day
			was, is := filepath.Join(comics, fmt.Sprintf("%s (%d)/%s 001.cbz", name(50), 1990+50%30, name(50))), filepath.Join(comics, fmt.Sprintf("%s (%d)/%s #1.cbz", name(50), 1990+50%30, name(50)))
			if day%2 == 1 {
				was, is = is, was
			}
			if err := os.Rename(was, is); err != nil {
				t.Fatal(err)
			}
		case 11: // one leaves
			os.Remove(filepath.Join(comics, fmt.Sprintf("%s (%d)/%s 002.cbz", name(n), 1990+n%30, name(n))))
		case 4:
			all = append(all, s.measure(fmt.Sprintf("day %d", day+1)))
			t.Logf("%+v", all[len(all)-1])
			counts[day] = rows()
			saveMeasures(t, "month.csv", all)
		}
	}
	st := s.scan(t, 2*time.Minute)
	t.Logf("%d questions in %d days, the last scan at %v", asked.Load(), days, st.LastScanAt)
	if now().Sub(st.LastScanAt).Abs() > 24*time.Hour {
		t.Errorf("the server's clock is not this test's: %v, %v", st.LastScanAt, now())
	}
	level(t, "memory in MB", all, 25, func(m measure) int { return m.memory })
	level(t, "open files", all, 3, func(m measure) int { return m.files })
	level(t, "threads", all, 4, func(m measure) int { return m.threads })
	level(t, "KB beside the library", all, 4096, func(m measure) int { return int(m.data) })
	for folder, n := range all[len(all)-1].folders {
		t.Logf("KB in %s: %d on day %d, %d on day %d", folder, all[len(all)/3].folders[folder], len(all)/3+1, n, len(all))
	}
	for table, n := range counts[days-1] {
		if was := counts[days/3][table]; n > was {
			t.Logf("rows in %s: %d on day %d, %d on day %d", table, was, days/3+1, n, days)
		}
	}
}

func rowCounts(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	names, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for names.Next() {
		var n string
		names.Scan(&n)
		tables = append(tables, n)
	}
	names.Close()
	got := map[string]int{}
	for _, name := range tables {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM "` + name + `"`).Scan(&n)
		got[name] = n
	}
	return got
}

// Three devices read comics of a scan's size, page after page without a pause,
// while LCS scans over and over. Each page has to be the right one, and what the
// server holds has to stay level.
func TestReadingWithoutAPause(t *testing.T) {
	long, err := time.ParseDuration(os.Getenv("LCS_READ_FOR"))
	if err != nil {
		t.Skip("LCS_READ_FOR=3h reads for that long")
	}
	comics := t.TempDir()
	const series, each, pages = 12, 5, 24
	sums := map[string][32]byte{}
	for n := range series * each {
		var es []entry
		for p := range pages {
			b := bigPage(n*100+p, 1988, 3056)
			sums[fmt.Sprintf("%d %d", n, p)] = sha256.Sum256(b)
			es = append(es, entry{fmt.Sprintf("%03d.jpg", p+1), b})
		}
		path := filepath.Join(comics, fmt.Sprintf("Series %02d", n/each), fmt.Sprintf("Series %02d %03d.cbz", n/each, n%each+1))
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, zipped(t, es...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	path, err := build()
	if err != nil {
		t.Fatal(err)
	}
	s := run(t, path, t.TempDir(), m{"scan_interval": "off"}, comics)
	s.scan(t, 5*time.Minute)
	library := s.library(t)
	if len(library) != series*each {
		t.Fatalf("%d comics are listed", len(library))
	}
	runtime.GC()

	end, asked, scans := time.Now().Add(long), &atomic.Int64{}, 0
	var done sync.WaitGroup
	for i := range 3 {
		r := &reader{t: t, s: s, name: fmt.Sprintf("device %d", i), random: rand.New(rand.NewPCG(uint64(i), 3)), asked: asked}
		done.Go(func() {
			for time.Now().Before(end) && !t.Failed() {
				comic := library[r.random.IntN(len(library))]
				var a, b int
				fmt.Sscanf(comic.Name, "Series %d %d.cbz", &a, &b)
				for p := range pages {
					page := r.do("GET", fmt.Sprintf("/comics/%s/pages/%d", comic.ID, p), nil)
					if sha256.Sum256(page) != sums[fmt.Sprintf("%d %d", a*each+b-1, p)] {
						t.Errorf("page %d of %s isn't its own", p, comic.Name)
					}
					r.do("PUT", "/reading/"+comic.ID, m{"current_page": p, "total_pages": pages, "read_at": time.Now().UnixMilli()})
				}
				r.do("GET", "/comics/"+comic.ID+"/cover", nil)
				r.do("GET", fmt.Sprintf("/comics/%s/pages/%d/thumbnail", comic.ID, r.random.IntN(pages)), nil)
				r.sync()
			}
		})
	}
	began := time.Now()
	every := max(long/90, 2*time.Second)
	var all []measure
	for next := began.Add(every); time.Now().Before(end) && !t.Failed(); {
		s.scan(t, 5*time.Minute)
		scans++
		if time.Now().After(next) {
			next = next.Add(every)
			all = append(all, s.measure(fmt.Sprint(int(time.Since(began).Seconds()))))
			saveMeasures(t, "reading.csv", all)
		}
	}
	done.Wait()
	t.Logf("%d questions and %d scans in %v", asked.Load(), scans, long)
	if len(all) < 9 {
		t.Fatalf("only %d measures", len(all))
	}
	level(t, "memory in MB", all, 25, func(m measure) int { return m.memory })
	level(t, "open files", all, 3, func(m measure) int { return m.files })
	level(t, "threads", all, 4, func(m measure) int { return m.threads })
}

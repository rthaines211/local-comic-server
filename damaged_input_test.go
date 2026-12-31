package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io/fs"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/internal/damage"
	"github.com/rthaines211/gutter-server/store"
)

// hugePNG says it is far larger than it is.
func hugePNG(w, h uint32) []byte {
	head := binary.BigEndian.AppendUint32([]byte("IHDR"), w)
	head = append(binary.BigEndian.AppendUint32(head, h), 8, 6, 0, 0, 0)
	b := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0d"), head...)
	b = binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(head))
	return append(b, "\x00\x00\x10\x00IDAT\x78\x9c"...)
}

// aroundCode finds in this program's own source what pattern says.
func aroundCode(t *testing.T, pattern string) [][]string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	var out [][]string
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		data, err := os.ReadFile(p)
		out = append(out, re.FindAllStringSubmatch(string(data), -1)...)
		return err
	})
	if err != nil || len(out) < 100 {
		t.Fatalf("%q: %v, %d found", pattern, err, len(out))
	}
	return out
}

// memoryOf is what a process holds now and the most it held, in MB (0 where that
// can't be told).
func memoryOf(pid int) (now, most int) {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.Atoi(f[1])
		switch f[0] {
		case "VmRSS:":
			now = n >> 10
		case "VmHWM:":
			most = n >> 10
		}
	}
	return now, most
}

// Damaged comics of every kind and requests that make no sense never stop the
// server, never take more memory than it is allowed, and never touch the good
// comics beside them.
//
// LCS_DAMAGE_FOR=1h runs it for that long, LCS_DAMAGE_SEED repeats a run.
func TestDamagedComicsAndRequests(t *testing.T) {
	lasts, seed := 12*time.Second, uint64(time.Now().UnixNano())
	if d, err := time.ParseDuration(os.Getenv("LCS_DAMAGE_FOR")); err == nil {
		lasts = d
	}
	if n, err := strconv.ParseUint(os.Getenv("LCS_DAMAGE_SEED"), 10, 64); err == nil {
		seed = n
	}
	t.Logf("LCS_DAMAGE_SEED=%d", seed)
	r := rand.New(rand.NewPCG(seed, 3))

	var whole, pictures [][]byte
	var ends []string
	files, _ := filepath.Glob("archive/testdata/*.*")
	books, _ := filepath.Glob("archive/testdata/epub/*.epub")
	for _, f := range append(files, books...) {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		switch ext := filepath.Ext(f); {
		case strings.HasPrefix(filepath.Base(f), "page"):
			pictures = append(pictures, data)
		case ext != ".go":
			whole, ends = append(whole, data), append(ends, ext)
		}
	}
	if len(whole) < 15 || len(pictures) < 3 {
		t.Fatalf("%d comics and %d pictures to damage", len(whole), len(pictures))
	}
	pictures = append(pictures, comicPage(1), hugePNG(60000, 60000), hugePNG(1<<31-1, 1), hugePNG(20000, 9000),
		[]byte("GIF89a\xff\xff\xff\xff\x80\x00\x00"), []byte("II*\x00\x08\x00\x00\x00"), []byte("BM\x00\x00"), []byte("RIFF\xff\xff\xff\xffWEBPVP8L"))
	info := []byte(`<?xml version="1.0"?><ComicInfo><Series>Odd</Series><Number>1</Number><Year>2020</Year><Pages><Page Image="0" Type="FrontCover" Bookmark="x"/></Pages></ComicInfo>`)

	odd := func(r *rand.Rand) string {
		return []string{"", "0", "-1", "1", "2", "9223372036854775807", "-9223372036854775808", "1e999", "NaN", "null", "..", "../../x", "%00", "\x00", "\xff\xfe",
			"é", strings.Repeat("A", 5000), "'; DROP TABLE issues; --", "%", "_", "a\nb", "true", "[]", "{}", "2020-13-45", "off", "1h", "single", "desc", "name"}[r.IntN(30)]
	}
	var routes [][]string
	for _, m := range aroundCode(t, `"(GET|PUT|POST|PATCH|DELETE) (/[^" ?]*)"`) {
		// None that adds or drops folders: a made-up one could be a real one here.
		// None that never ends.
		if p := m[2]; !strings.Contains(p, "/dirs") && !strings.Contains(p, "-dir") && !strings.HasSuffix(p, "/events") {
			routes = append(routes, m)
		}
	}
	fields := aroundCode(t, "([\\w.\\[\\]*]+)\\s+`json:\"(\\w+)")

	s := newRealServer(t, "GUTTER_WRITEBACK=true",
		// Nothing here may ask the internet for anything.
		"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "http_proxy=", "https_proxy=", "NO_PROXY=", "no_proxy=")
	good := zipComic(comicPage(0), comicPage(1))
	s.write("Comics/Good/Good 001.cbz", good)
	s.write("beside.cbz", good)
	goodID := store.PathToID("Good/Good 001.cbz")
	s.start()
	s.ready()

	// What a server with these comics may hold: its own limit is 1 GB, and what
	// the decoders take comes on top.
	const mostMB = 2500
	asked, made, most := 0, 0, 0
	var scans time.Duration
	alive := func(round int) {
		t.Helper()
		defer s.out.shorten(20000)
		select {
		case <-s.exited:
			t.Fatalf("round %d: the server ended:\n%s", round, s.out)
		default:
		}
		if log := s.out.String(); strings.Contains(log, "panic") || strings.Contains(log, "goroutine ") {
			at := max(0, min(strings.Index(log+"panic", "panic"), strings.Index(log+"goroutine ", "goroutine "))-2000)
			t.Fatalf("round %d: something tripped:\n%s", round, log[at:min(len(log), at+8000)])
		}
		_, m := memoryOf(s.cmd.Process.Pid)
		if most = max(most, m); most > mostMB {
			t.Fatalf("round %d: the server took %d MB", round, most)
		}
	}
	end := time.Now().Add(lasts)
	round := 0
	for ; round == 0 || time.Now().Before(end); round++ {
		os.RemoveAll(filepath.Join(s.comics, "Odd"))
		for i := range 25 {
			var data []byte
			k := r.IntN(len(whole))
			ext := ends[k]
			if r.IntN(2) == 0 {
				data = damage.Do(r, whole[k], whole[r.IntN(len(whole))])
			} else { // whole on the outside
				var b bytes.Buffer
				zw := zip.NewWriter(&b)
				for p := range 1 + r.IntN(3) {
					pic := pictures[r.IntN(len(pictures))]
					if r.IntN(3) > 0 {
						pic = damage.Do(r, pic, pictures[r.IntN(len(pictures))])
					}
					w, _ := zw.Create(fmt.Sprintf("%d.%s", p, []string{"jpg", "png", "webp", "avif", "jxl", "tif", "gif", "heic", ""}[r.IntN(9)]))
					w.Write(pic)
				}
				w, _ := zw.Create("ComicInfo.xml")
				w.Write(damage.Do(r, info, info))
				zw.Close()
				data, ext = b.Bytes(), ".cbz"
			}
			if r.IntN(10) == 0 {
				ext = []string{".cbz", ".cbr", ".cb7", ".cbt", ".pdf", ".epub"}[r.IntN(6)]
			}
			s.write(fmt.Sprintf("Comics/Odd/Odd %d/Odd %03d%s", i%5, i, ext), data)
			// Not from just now, or a scan waits to see if it is still being copied.
			when := time.Now().Add(-time.Hour - time.Duration(r.IntN(1e6))*time.Second)
			if err := os.Chtimes(s.path(fmt.Sprintf("Comics/Odd/Odd %d/Odd %03d%s", i%5, i, ext)), when, when); err != nil {
				t.Fatal(err)
			}
			made++
		}
		if runtime.GOOS == "linux" {
			alive(round)
		}
		scanning := time.Now()
		s.scan()
		scans += time.Since(scanning)
		alive(round)

		var ids, series []string
		var lib struct {
			Series []struct {
				ID     string `json:"id"`
				Issues []struct {
					ID string `json:"id"`
				} `json:"issues"`
			} `json:"series"`
		}
		code, body := s.ask("GET", "/sync?since=0", "")
		if err := json.Unmarshal(body, &lib); code != 200 || err != nil {
			t.Fatalf("round %d: sync: %d %v", round, code, err)
		}
		for _, sr := range lib.Series {
			series = append(series, sr.ID)
			for _, is := range sr.Issues {
				ids = append(ids, is.ID)
			}
		}
		if !slices.Contains(ids, goodID) {
			files, _ := os.ReadDir(filepath.Join(s.comics, "Good"))
			t.Fatalf("round %d: the good comic isn't listed; its folder has %v, the library %s:\n%s", round, files, body, s.out)
		}

		var jobs []func()
		for _, id := range ids {
			for _, p := range []string{"/info", "/cover", "/manifest", "/pages/0", "/pages/1", "/pages/2", "/pages/0/thumbnail"} {
				jobs = append(jobs, func() { s.ask("GET", "/comics/"+id+p, "") })
			}
		}
		for range 300 {
			route := routes[r.IntN(len(routes))]
			seen := rand.New(rand.NewPCG(r.Uint64(), 4))
			path := regexp.MustCompile(`\{[^}]*\}`).ReplaceAllStringFunc(route[2], func(name string) string {
				switch {
				case name == "{$}":
					return ""
				case seen.IntN(4) == 0 || len(ids) == 0:
					return url.PathEscape(odd(seen))
				case strings.Contains(route[2], "/comics/") || strings.Contains(route[2], "/reading/"):
					return url.PathEscape(ids[seen.IntN(len(ids))])
				case seen.IntN(2) == 0:
					return strconv.Itoa(seen.IntN(5))
				}
				return url.PathEscape(series[seen.IntN(len(series))])
			})
			q := url.Values{}
			for _, k := range []string{"since", "page", "limit", "sort", "filter", "q", "search", "series", "path", "publisher", "year", "width", "w", "name", "offset"} {
				if seen.IntN(4) == 0 {
					q.Set(k, odd(seen))
				}
			}
			text := ""
			if route[1] != "GET" {
				obj := map[string]any{}
				for _, f := range fields {
					if f[2] == "dir" || f[2] == "path" || seen.IntN(3) == 0 {
						continue
					}
					var v any = odd(seen)
					switch kind := strings.TrimPrefix(f[1], "*"); {
					case strings.HasPrefix(kind, "int"), kind == "float64":
						v = []int{0, 1, -1, 2, 1 << 40, -1 << 62}[seen.IntN(6)]
					case kind == "bool":
						v = seen.IntN(2) == 0
					case kind == "[]string":
						v = []string{odd(seen), ids[seen.IntN(len(ids))], series[seen.IntN(len(series))]}
					case strings.HasPrefix(kind, "[]"):
						v = []any{}
					case strings.Contains(f[2], "series"):
						v = series[seen.IntN(len(series))]
					case strings.Contains(f[2], "id"):
						v = ids[seen.IntN(len(ids))]
					case kind != "string":
						continue
					}
					obj[f[2]] = v
				}
				b, _ := json.Marshal(obj)
				if seen.IntN(4) == 0 {
					b = damage.Do(seen, b, b)
				}
				if text = string(b); strings.HasPrefix(path, "/_admin/") {
					form := url.Values{}
					for k, v := range obj {
						form.Set(k, fmt.Sprint(v))
					}
					text = form.Encode()
				}
			}
			jobs = append(jobs, func() { s.ask(route[1], path+"?"+q.Encode(), text) })
		}
		asked += len(jobs)
		r.Shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
		next := make(chan func())
		var busy sync.WaitGroup
		for range 8 {
			busy.Go(func() {
				for f := range next {
					f()
				}
			})
		}
		for _, f := range jobs {
			next <- f
		}
		close(next)
		busy.Wait()
		alive(round)

		// A request may have renamed the good comic; its pages are whole wherever it is.
		found := 0
		filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && !strings.Contains(p, "Odd ") && slices.Contains([]string{".cbz", ".cbr", ".cb7", ".cbt"}, filepath.Ext(p)) {
				if data, _ := os.ReadFile(p); bytes.Contains(data, []byte("page 0")) && bytes.Contains(data, []byte("page 1")) {
					found++
				}
			}
			return nil
		})
		if found != 2 {
			t.Fatalf("round %d: %d good comics are left, want 2", round, found)
		}
		if _, err := os.Stat(s.path("Comics/Good/Good 001.cbz")); err != nil {
			os.RemoveAll(s.comics)
			s.write("Comics/Good/Good 001.cbz", good)
		}
		if round%20 == 19 {
			now, _ := memoryOf(s.cmd.Process.Pid)
			t.Logf("round %d: %d damaged comics, %d requests, %d MB now, %d MB at most", round+1, made, asked, now, most)
		}
	}
	if code, b := s.ask("GET", "/comics/"+goodID+"/pages/1", ""); code != 200 && code != 404 || code == 200 && !bytes.Equal(b, comicPage(1)) {
		t.Errorf("a page of the good comic: %d", code)
	}
	alive(round)
	t.Logf("%d rounds, %d damaged comics, %d requests, %d MB at most, scans %s of %s", round, made, asked, most, scans.Round(time.Second), lasts)
}

// A damaged settings file is refused with its name, or read; it never trips LCS.
func TestDamagedSettings(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 5))
	path := filepath.Join(t.TempDir(), "config.yaml")
	whole := []byte("port: 8081\ncomic_dirs:\n  - /nowhere/Comics\ndb_path: x.db\nscan_interval: \"6h\"\nauto_pipeline: true\npush: {topic: a, key: b}\nmylar_url: http://x\ncbr_cache_max_gb: 2.5\n")
	odd := []byte("&a [*a, *a] !!binary | - ? : {{{{ \t\x00 << *b \"\\x\" 1e999 .nan ~")
	for range 10000 {
		data := damage.Do(r, whole, odd)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if cfg, err := config.Load(path); err == nil && cfg == nil {
			t.Fatalf("no settings and no error for %q", data)
		}
		kept, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")) // copies of the damaged ones
		for _, f := range kept {
			os.Remove(f)
		}
	}
}

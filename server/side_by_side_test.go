package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// slowComic is an open comic whose pages take a while.
type slowComic struct {
	page   []byte
	pages  int
	read   func(i int)
	broken atomic.Bool
}

func (c *slowComic) PageCount() int       { return c.pages }
func (c *slowComic) PageNames() []string  { return make([]string, c.pages) }
func (c *slowComic) ComicInfoXML() []byte { return nil }
func (c *slowComic) Close() error         { c.broken.Store(true); return nil }
func (c *slowComic) PageAt(i int) (io.ReadCloser, string, error) {
	c.read(i)
	if c.broken.Load() {
		return nil, "", errors.New("broken")
	}
	return io.NopCloser(bytes.NewReader(c.page)), "image/png", nil
}

// openAs has the server find comic already open, as r.
func openAs(t *testing.T, comic string, r archive.Reader) (h http.Handler, id string) {
	t.Helper()
	srv := newTestServer(t)
	path := filepath.Join(srv.ComicDirs[0], comic)
	copyFixture(t, "test.cbz", path)
	archiveMu.Lock()
	archiveCache[path] = &cachedArchive{path: path, stamp: fileStamp(path), reader: r}
	archiveMu.Unlock()
	return srv.NewRouter(), pathToID(comic)
}

func TestPagesOfOneComicSideBySide(t *testing.T) {
	const wait = 200 * time.Millisecond
	h, id := openAs(t, "Saga/Saga 001.cbz", &slowComic{page: pngBytes(t, 4, 6), pages: 9, read: func(int) { time.Sleep(wait) }})
	start := time.Now()
	var wg sync.WaitGroup
	for i := range 5 {
		wg.Go(func() {
			if w := get(h, fmt.Sprintf("/comics/%s/pages/%d", id, i)); w.Code != 200 {
				t.Errorf("page %d: %d", i, w.Code)
			}
		})
	}
	wg.Wait()
	if took := time.Since(start); took > 2*wait {
		t.Errorf("five pages took %v, one takes %v", took, wait)
	}
}

func TestPageLoadsWhileAComicIsMeasured(t *testing.T) {
	goOn := make(chan struct{})
	h, id := openAs(t, "Saga/Saga 001.cbz", &slowComic{page: pngBytes(t, 4, 6), pages: 9, read: func(i int) {
		if i == 5 {
			<-goOn
		}
	}})
	measured := make(chan int)
	go func() { measured <- get(h, "/comics/"+id+"/manifest").Code }()
	for i := range 3 {
		if w := get(h, fmt.Sprintf("/comics/%s/pages/%d", id, i)); w.Code != 200 {
			t.Errorf("page %d: %d", i, w.Code)
		}
	}
	select {
	case <-measured:
		t.Error("measured already")
	default:
	}
	close(goOn)
	if code := <-measured; code != 200 {
		t.Errorf("manifest: %d", code)
	}
}

// The file went bad while several pages are asked for: it is opened again once,
// under all of them.
func TestLostFileIsOpenedAgainUnderManyPages(t *testing.T) {
	bad := &slowComic{pages: 1, read: func(int) {}}
	bad.broken.Store(true)
	h, id := openAs(t, "Saga/Saga 001.cbz", bad)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if w := get(h, "/comics/"+id+"/pages/0"); w.Code != 200 {
				t.Errorf("%d %s", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
}

func TestReadAhead(t *testing.T) {
	var now, most atomic.Int32
	a := newReadAhead(20, 4, func(i int) func() int {
		if i%5 == 0 {
			return nil
		}
		return func() int {
			most.Store(max(most.Load(), now.Add(1)))
			time.Sleep(5 * time.Millisecond)
			now.Add(-1)
			return i * i
		}
	})
	for i := range 20 {
		if i == 7 || i == 8 {
			continue // the loop didn't want these
		}
		got, ok := a.take(i)
		if ok != (i%5 != 0) || ok && got != i*i {
			t.Errorf("turn %d: %d, %v", i, got, ok)
		}
	}
	if n := most.Load(); n < 2 || n > 6 { // 4, and two nobody waited for
		t.Errorf("%d at once", n)
	}
	if len(a.reading) > 0 {
		t.Errorf("left: %v", a.reading)
	}
}

func TestLargeComicsTakeTurns(t *testing.T) {
	dir := t.TempDir()
	large := func(name string) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		f.Truncate(largeComic) // takes no space
		f.Close()
		return p
	}
	done := takeTurn(large("a.cbr"))
	takeTurn(large("b.cbz"))()
	next := make(chan struct{})
	go func() { takeTurn(large("c.cb7"))(); close(next) }()
	select {
	case <-next:
		t.Error("two large ones at once")
	case <-time.After(50 * time.Millisecond):
	}
	done()
	<-next
}

// slowDisk makes the first comic of each series take a while.
func slowDisk(t *testing.T, wait time.Duration) {
	t.Helper()
	old := readFront
	t.Cleanup(func() { readFront = old })
	readFront = func(path string) (archive.Front, error) {
		time.Sleep(wait)
		return old(path)
	}
}

// everything is what a scan stored, but for when.
func everything(t *testing.T, st *store.Store) string {
	t.Helper()
	var out strings.Builder
	for _, q := range []string{
		`SELECT id||'|'||name||'|'||issue_count||'|'||cover_path||'|'||writer||'|'||publisher||'|'||year FROM series ORDER BY id`,
		`SELECT id||'|'||series_id||'|'||filename||'|'||number||'|'||position||'|'||size FROM issues ORDER BY id`,
		`SELECT issue_id||'|'||title||'|'||date||'|'||number||'|'||COALESCE(problem, '-') FROM issue_file_dates ORDER BY issue_id`,
		`SELECT series_id||'|'||genre FROM series_genres ORDER BY series_id, genre`,
	} {
		rows, err := st.DB().Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out.WriteString(s + "\n")
		}
		rows.Close()
	}
	return out.String()
}

func TestScanReadsSeriesSideBySide(t *testing.T) {
	root := t.TempDir()
	for i := range 30 {
		dir := fmt.Sprintf("Series %02d", i)
		tagged(t, root, dir+"/Part One.cbz", fmt.Sprintf("<Number>%d</Number><Title>One of %d</Title><Genre>G%d</Genre>", i+7, i, i%3))
		tagged(t, root, dir+"/Part Two.cbz", fmt.Sprintf("<Number>%d</Number>", i+8))
		addComics(t, root, dir+"/Part Three.cbz")
	}
	addDamaged(t, root, maxConsecutiveScanFailures+2)
	copyFixture(t, "rar5.cbr", filepath.Join(root, "Rar", "Rar 001.cbr"))

	const wait = 50 * time.Millisecond
	slowDisk(t, wait)
	scan := func() (string, []string, time.Duration) {
		srv := newTestServer(t)
		start := time.Now()
		snap := mustScan(t, srv, root)
		took := time.Since(start)
		var warnings []string
		for _, e := range snap.LogEntries {
			if e.Level == "WARN" {
				warnings = append(warnings, e.Message)
			}
		}
		return everything(t, srv.Store), warnings, took
	}
	many, warned, took := scan()
	SetScanFileDelay(1) // one at a time
	defer SetScanFileDelay(0)
	one, warnedOne, tookOne := scan()
	if many != one {
		t.Errorf("side by side:\n%s\none at a time:\n%s", many, one)
	}
	if !slices.Equal(warned, warnedOne) {
		t.Errorf("warnings %q, one at a time %q", warned, warnedOne)
	}
	// The damaged ones are opened again, by themselves.
	if took*2 > tookOne {
		t.Errorf("side by side %v, one at a time %v", took, tookOne)
	}
}

func TestScanIsThreeTimesFasterOnASlowDisk(t *testing.T) {
	root := t.TempDir()
	const n, wait = 36, 100 * time.Millisecond
	for i := range n {
		addComics(t, root, fmt.Sprintf("Series %02d/x 001.cbz", i))
	}
	slowDisk(t, wait)
	start := time.Now()
	mustScan(t, newTestServer(t), root)
	if took := time.Since(start); took > n*wait/3 {
		t.Errorf("took %v, one at a time takes %v", took, n*wait)
	}
}

// A comic that couldn't be read ahead, because its drive was away for a moment,
// isn't taken for a damaged one.
func TestScanReadsAgainWhatFailedAhead(t *testing.T) {
	root := t.TempDir()
	for i := range 12 {
		tagged(t, root, fmt.Sprintf("Series %02d/x 001.cbz", i), "")
	}
	old := readFront
	defer func() { readFront = old }()
	var failed sync.Map
	readFront = func(path string) (archive.Front, error) {
		if _, again := failed.LoadOrStore(path, true); !again {
			return archive.Front{}, errors.New("away")
		}
		return old(path)
	}
	srv := newTestServer(t)
	if snap := mustScan(t, srv, root); snap.WarningCount > 0 {
		t.Errorf("%d warnings", snap.WarningCount)
	}
	for i := range 12 {
		if s, err := srv.Store.GetSeries(fmt.Sprintf("series-%02d", i)); err != nil || s.Writer != "W" {
			t.Errorf("series %d: %+v, %v", i, s, err)
		}
	}
}

// Task 63: a scan leaves no unpacked pages behind.
func TestScanUnpacksNothing(t *testing.T) {
	unpacked := t.TempDir()
	archive.SetCBRCacheDir(unpacked)
	defer archive.SetCBRCacheDir("")
	srv := newTestServer(t)
	for _, name := range []string{"rar5.cbr", "rar5-solid.cbr", "solid.cb7", "ustar.cbt"} {
		// No number in the name, so its details are asked too.
		copyFixture(t, name, filepath.Join(srv.ComicDirs[0], name, "Part One"+filepath.Ext(name)))
		copyFixture(t, name, filepath.Join(srv.ComicDirs[0], name, "Part Two"+filepath.Ext(name)))
	}
	mustScan(t, srv, srv.ComicDirs...)
	if left, _ := os.ReadDir(unpacked); len(left) > 0 {
		t.Errorf("the scan left %v", left)
	}
	if covers, _ := filepath.Glob(filepath.Join(srv.CoverDir, "series_*.jpg")); len(covers) != 4 {
		t.Errorf("covers: %v", covers)
	}
}

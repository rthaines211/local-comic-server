package server

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/server/admin"
)

// TestMain keeps the pages one test asks for from slowing the scans of the next.
func TestMain(m *testing.M) {
	readerStays = 0
	os.Exit(m.Run())
}

func someoneReading(t *testing.T) {
	t.Helper()
	old := readerStays
	readerStays = time.Hour
	readsPage()()
	t.Cleanup(func() { readerStays = old; lastPageRead.Store(0) })
}

// While someone reads, a scan reads one comic at a time and leaves the drive
// alone in between, starts none while a page is on its way, and still ends.
func TestScanGivesWayToAReader(t *testing.T) {
	root := t.TempDir()
	const n = 12
	for i := range n {
		addComics(t, root, fmt.Sprintf("Series %02d/x 001.cbz", i))
	}
	var now, most, during atomic.Int64
	old := openFront
	t.Cleanup(func() { openFront = old })
	const wait = 40 * time.Millisecond
	openFront = func(path string, n int) (archive.Reader, error) {
		most.Store(max(most.Load(), now.Add(1)))
		defer now.Add(-1)
		if pagesUnderway.Load() > 0 {
			during.Add(1)
		}
		time.Sleep(wait)
		return old(path, n)
	}

	someoneReading(t)
	stop := make(chan struct{})
	var reader sync.WaitGroup
	reader.Go(func() { // a page of 50 ms every 100
		for {
			done := readsPage()
			time.Sleep(50 * time.Millisecond)
			done()
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	})
	start := time.Now()
	srv := newTestServer(t)
	mustScan(t, srv, root)
	took := time.Since(start)
	close(stop)
	reader.Wait()
	if most.Load() != 1 {
		t.Errorf("%d at once", most.Load())
	}
	if during.Load() > 2 { // a page can come just after the scan looked
		t.Errorf("%d of %d comics were begun while a page was on its way", during.Load(), n)
	}
	if took < 2*n*wait-wait {
		t.Errorf("took %v: no rest for the drive", took)
	}
	if got := len(library(t, srv.Store)); got != n {
		t.Errorf("%d series", got)
	}
}

// A page that never comes (its drive hangs) doesn't hold up a scan for good.
func TestGivingWayEnds(t *testing.T) {
	someoneReading(t)
	defer readsPage()()
	start := time.Now()
	giveWay(0)
	if took := time.Since(start); took < leastWait || took > leastWait+500*time.Millisecond {
		t.Errorf("waited %v", took)
	}
	start = time.Now()
	giveWay(time.Hour)
	if took := time.Since(start); took > 2*mostWait+time.Second {
		t.Errorf("waited %v", took)
	}
}

// The app asks how it goes every five seconds, all day. That must not touch the
// comics folders, or their drive never sleeps.
func TestStatusLeavesTheDrivesAlone(t *testing.T) {
	srv, dir, get := scanPDFs(t, func(dir string) {
		addEPUB(t, filepath.Join(dir, "Mixed", "Mixed 001.epub"), "calibre.epub")
		addEPUB(t, filepath.Join(dir, "Mixed", "Mixed 002.epub"), "locked.epub")
	})
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	os.Remove(filepath.Join(dir, "Mixed", "Mixed 002.epub"))
	if w := get("/library/refresh/status"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if got := lockedEPUBs(srv.ComicDirs); len(got) != 1 {
		t.Errorf("asking looked at the drive: %q", got)
	}
	mustScan(t, srv, dir)
	if got := lockedEPUBs(srv.ComicDirs); len(got) != 0 {
		t.Errorf("still named after a scan: %q", got)
	}
}

// Someone reads a CBR while more are opened than are kept open, with a page cache
// that is always full: no page of it goes missing.
func TestReadingACBRWhileManyAreOpened(t *testing.T) {
	archive.SetCBRCacheDir(t.TempDir())
	archive.SetCBRCacheMaxGB(1e-9) // one byte
	t.Cleanup(func() { archive.SetCBRCacheDir(""); archive.SetCBRCacheMaxGB(0) })
	srv := newTestServer(t)
	root := srv.ComicDirs[0]
	id := func(i int) string { return pathToID(fmt.Sprintf("Saga/Saga %03d.cbr", i)) }
	const others = 3 * openComics
	for i := range others + 1 {
		copyFixture(t, "rar5.cbr", filepath.Join(root, "Saga", fmt.Sprintf("Saga %03d.cbr", i)))
	}
	h := srv.NewRouter()
	c, err := getArchive(filepath.Join(root, "Saga", "Saga 000.cbr"))
	if err != nil {
		t.Fatal(err)
	}
	pages := c.reader.PageCount()
	want := make([]string, pages)
	for i := range want {
		rc, _, err := c.pageAt(i)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		want[i] = string(b)
	}
	c.release()

	var wg sync.WaitGroup
	for i := 1; i <= others; i++ {
		wg.Go(func() {
			if w := get(h, "/comics/"+id(i)+"/pages/0"); w.Code != http.StatusOK {
				t.Errorf("comic %d: %d %s", i, w.Code, w.Body)
			}
			archive.EvictCBRCache()
		})
	}
	for turn := range 60 {
		p := turn % pages
		if w := get(h, "/comics/"+id(0)+"/pages/"+strconv.Itoa(p)); w.Code != http.StatusOK || w.Body.String() != want[p] {
			t.Fatalf("page %d at turn %d: %d %.100s", p, turn, w.Code, w.Body)
		}
	}
	wg.Wait()
}

// What a scan leaves is read afterwards. That gives way to a reader too.
func TestReadingDetailsGivesWay(t *testing.T) {
	root := t.TempDir()
	const n = 4
	for i := range n {
		addComics(t, root, fmt.Sprintf("Series %02d/x 001.cbz", i))
	}
	old := scanDetailsTime
	scanDetailsTime = 0 // the scan leaves all of it
	t.Cleanup(func() { scanDetailsTime = old })
	srv := newTestServer(t)
	mustScan(t, srv, root)
	if left, err := srv.Store.ListUnreadFiles(); err != nil || len(left) != n {
		t.Fatalf("%v, %d series left to read, want %d", err, len(left), n)
	}

	someoneReading(t)
	defer readsPage()()
	start := time.Now()
	if err := ReadFileDetails(srv.Store, func() bool { return false }); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < (n-1)*leastWait {
		t.Errorf("took %v: it didn't wait for the page", took)
	}
	if left, err := srv.Store.ListUnreadFiles(); err != nil || len(left) != 0 {
		t.Errorf("%v, %d series weren't read", err, len(left))
	}
}

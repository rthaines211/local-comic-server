//go:build linux

package wholeserver

import (
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Two iPads on which someone turns pages, a third that downloads comic after
// comic, and scans that go on all the time and find something new each time, all
// from one slow network drive. The iPads are made up: they ask what SpinRack
// asks, five pages ahead. Nothing may fail, and nobody may wait long.
func TestABusyHousehold(t *testing.T) {
	long, err := time.ParseDuration(os.Getenv("LCS_HOUSE_FOR"))
	if err != nil {
		t.Skip("LCS_HOUSE_FOR=10m reads for that long")
	}
	const series, each, pages = 10, 4, 24
	nas := t.TempDir()
	scan, chance := make([]byte, 1200<<10), rand.NewChaCha8([32]byte{})
	comic := func(sr, n int) {
		var es []entry
		for p := range pages {
			chance.Read(scan)
			es = append(es, entry{fmt.Sprintf("%03d.jpg", p+1), slices.Concat(bigPage(n*100+p, 1400, 2150), scan)})
		}
		path := filepath.Join(nas, fmt.Sprintf("Series %02d", sr), fmt.Sprintf("Series %02d %03d.cbz", sr, n))
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, zipped(t, es...), 0o644); err != nil {
			t.Error(err)
		}
		old := time.Now().Add(-time.Hour) // not one that is still being copied
		os.Chtimes(path, old, old)
	}
	for n := range series * each {
		comic(n/each, n%each+1)
	}
	_, drive := slowly(t, nas, 10*time.Millisecond)
	path, err := build()
	if err != nil {
		t.Fatal(err)
	}
	s := run(t, path, t.TempDir(), map[string]any{"scan_interval": "off"}, drive)
	s.scan(t, 5*time.Minute)
	library := s.library(t)
	if len(library) != series*each {
		t.Fatalf("%d comics are listed", len(library))
	}

	var mu sync.Mutex
	took := map[string][]time.Duration{} // by what someone waited for
	note := func(what string, began time.Time) {
		mu.Lock()
		took[what] = append(took[what], time.Since(began))
		mu.Unlock()
	}
	end, asked := time.Now().Add(long), &atomic.Int64{}
	going := func() bool { return time.Now().Before(end) && !t.Failed() }
	var done sync.WaitGroup
	device := func(name string, n uint64) *reader {
		return &reader{t: t, s: s, name: name, random: rand.New(rand.NewPCG(n, 5)), asked: asked}
	}
	for i := range 2 {
		r := device(fmt.Sprintf("iPad %d", i+1), uint64(i))
		done.Go(func() {
			for going() {
				comic := library[r.random.IntN(len(library))]
				id := url.PathEscape(comic.ID)
				here := make([]chan struct{}, pages)
				opened := time.Now()
				r.do("GET", "/comics/"+id+"/info", nil)
				var loads sync.WaitGroup
				load := func(p int) {
					if p >= pages || here[p] != nil {
						return
					}
					here[p] = make(chan struct{})
					loads.Go(func() {
						defer close(here[p])
						began := time.Now()
						r.do("GET", fmt.Sprintf("/comics/%s/pages/%d", id, p), nil)
						note("a page, from asking to having it", began)
					})
				}
				fast := r.random.IntN(4) == 0 // flips through to find a place
				for p := 0; p < pages && going(); p++ {
					turned := time.Now()
					for ahead := range 6 {
						load(p + ahead)
					}
					<-here[p]
					if p == 0 {
						note("the first page of a comic", opened)
					} else {
						note("a page turn", turned)
					}
					r.do("PUT", "/reading/"+id, m{"current_page": p, "total_pages": pages, "read_at": time.Now().UnixMilli()})
					if fast {
						time.Sleep(150 * time.Millisecond)
					} else {
						time.Sleep(time.Second + time.Duration(r.random.IntN(2000))*time.Millisecond)
					}
				}
				loads.Wait()
				r.sync()
			}
		})
	}
	done.Go(func() {
		r := device("iPad 3", 9)
		for n := 0; going(); n++ {
			id := url.PathEscape(library[r.random.IntN(len(library))].ID)
			began := time.Now()
			if n%2 == 0 { // as SpinRack does it
				for p := 0; p < pages && going(); p++ {
					r.do("GET", fmt.Sprintf("/comics/%s/pages/%d", id, p), nil)
				}
			} else if b := r.do("GET", "/comics/"+id+"/download", nil); len(b) < pages*len(scan) {
				t.Errorf("a download of %d bytes", len(b))
			}
			note("a whole comic downloaded", began)
		}
	})
	added := 0
	for going() {
		began := time.Now()
		s.scan(t, 5*time.Minute)
		note("a scan", began)
		if added < 30 {
			comic(added%series, each+1+added/series)
			added++
		}
		time.Sleep(time.Second)
	}
	done.Wait()
	if got := len(s.library(t)); got < series*each+added-1 {
		t.Errorf("%d comics are listed, %d were added", got, added)
	}
	t.Logf("%d questions in %v, and %d new comics", asked.Load(), long, added)
	for what, all := range took {
		slices.Sort(all)
		t.Logf("%s: %d times, half within %v, 99 of 100 within %v, the slowest %v", what, len(all),
			all[len(all)/2].Round(time.Millisecond), all[len(all)*99/100].Round(time.Millisecond), all[len(all)-1].Round(time.Millisecond))
	}
	for _, what := range []string{"a page, from asking to having it", "a page turn", "the first page of a comic"} {
		if all := took[what]; len(all) > 0 && all[len(all)-1] > 5*time.Second {
			t.Errorf("%s took %v once", what, all[len(all)-1])
		}
	}
}

package archive

import (
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"testing"
)

// Twenty comics opened three times at once, with room for only a few of them:
// each gives all its pages.
func TestTwentyCBRsOpenedThreeTimesAtOnce(t *testing.T) {
	useCBRCache(t, t.TempDir())
	var evicting sync.WaitGroup
	oldEvict, oldMax := evictSoon, cbrCacheMaxBytes
	evictSoon = func() { evicting.Go(EvictCBRCache) }
	defer func() { evictSoon, cbrCacheMaxBytes = oldEvict, oldMax }()
	dir := t.TempDir()
	const pages = 12
	paths := make([]string, 20)
	for i := range paths {
		var files [][2]string
		for p := range pages {
			files = append(files, [2]string{fmt.Sprintf("%02d.jpg", p), fmt.Sprintf("comic %d page %d", i, p)})
		}
		paths[i] = filepath.Join(dir, fmt.Sprintf("Saga %03d.cbr", i))
		write(t, paths[i], rar4(files...))
	}
	for _, limit := range []int64{0, 1000} { // no limit, then a few comics' worth
		cbrCacheMaxBytes = limit
		var wg sync.WaitGroup
		for i, path := range paths {
			for range 3 {
				wg.Go(func() {
					r, err := Open(path)
					if err != nil {
						t.Errorf("%s: %v", filepath.Base(path), err)
						return
					}
					defer r.Close()
					if r.PageCount() != pages {
						t.Errorf("%s: %d pages", filepath.Base(path), r.PageCount())
						return
					}
					for p := range pages {
						rc, _, err := r.PageAt(p)
						if err != nil {
							t.Error(err)
							return
						}
						b, _ := io.ReadAll(rc)
						rc.Close()
						if want := fmt.Sprintf("comic %d page %d", i, p); string(b) != want {
							t.Errorf("got %q, want %q", b, want)
						}
					}
				})
			}
		}
		wg.Wait()
		evicting.Wait()
	}
}

// A comic that is over the limit alone keeps its pages while it is open, and
// goes once it is closed.
func TestOpenCBRIsNotEvicted(t *testing.T) {
	useCBRCache(t, t.TempDir())
	var evicting sync.WaitGroup
	oldEvict, oldMax := evictSoon, cbrCacheMaxBytes
	evictSoon = func() { evicting.Go(EvictCBRCache) }
	cbrCacheMaxBytes = 5
	defer func() { evictSoon, cbrCacheMaxBytes = oldEvict, oldMax }()
	path := filepath.Join(t.TempDir(), "Saga 001.cbr")
	write(t, path, rar4([2]string{"1.jpg", "one"}, [2]string{"2.jpg", "two"}))
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	evicting.Wait()
	pages := func(want bool) {
		t.Helper()
		EvictCBRCache()
		rc, _, err := first.PageAt(1)
		if err == nil {
			rc.Close()
		}
		if (err == nil) != want {
			t.Errorf("page: %v, want it there: %v", err, want)
		}
	}
	pages(true)
	second.Close()
	second.Close() // counts once
	pages(true)
	first.Close()
	pages(false)
}

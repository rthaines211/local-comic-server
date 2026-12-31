package archive

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
)

// Twenty comics opened three times at once, with room for only a few of them:
// each gives all its pages, or is unpacked again.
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
					if r.PageCount() != pages {
						t.Errorf("%s: %d pages", filepath.Base(path), r.PageCount())
						return
					}
					for p := range pages {
						rc, _, err := r.PageAt(p)
						if err != nil && limit > 0 && errors.Is(err, fs.ErrNotExist) {
							return // cleared since; the server opens it again
						}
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

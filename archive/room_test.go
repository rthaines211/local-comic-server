package archive

import (
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// However many pictures are asked for at once, those being worked on fit in
// pictureRoom.
func TestPicturesWaitForRoom(t *testing.T) {
	large := encoded(t, func(w io.Writer) error {
		return jpeg.Encode(w, image.NewGray(image.Rect(0, 0, 9000, 9000)), nil)
	})
	each := roomFor(large)
	if each < 9000*9000 {
		t.Fatalf("a picture of 81 MB takes %d", each)
	}
	var wg sync.WaitGroup
	var now, most atomic.Int64
	for range 12 {
		wg.Go(func() {
			err := WithPicture(large, func(img image.Image) error {
				n := now.Add(each)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				// Until there was a second one beside it, however busy this computer is.
				for end := time.Now().Add(10 * time.Second); most.Load() < 2*each && time.Now().Before(end); {
					time.Sleep(time.Millisecond)
				}
				time.Sleep(20 * time.Millisecond)
				now.Add(-each)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if most.Load() > pictureRoom || most.Load() < 2*each {
		t.Errorf("%d MB at once", most.Load()>>20)
	}
	if n := roomFor([]byte("no picture")); n != 1 {
		t.Errorf("no picture takes %d", n)
	}
}

// Pages a power cut left empty, or that someone cleared away, are unpacked again.
func TestLostPagesAreUnpackedAgain(t *testing.T) {
	cache := t.TempDir()
	useCBRCache(t, cache)
	path := filepath.Join(t.TempDir(), "Saga 001.cbr")
	write(t, path, rar4([2]string{"1.jpg", "one"}, [2]string{"2.jpg", "two"}))
	second := func() string {
		r, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		rc, _, err := r.PageAt(1)
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		b, _ := io.ReadAll(rc)
		return string(b)
	}
	second()
	page := filepath.Join(cache, cbrCacheKey(path), "page_0001.jpg")
	for _, spoil := range []func() error{
		func() error { return os.Truncate(page, 0) },
		func() error { return os.Remove(page) },
	} {
		if err := spoil(); err != nil {
			t.Fatal(err)
		}
		if got := second(); got != "two" {
			t.Errorf("%q", got)
		}
	}
}

func TestHalfUnpackedFoldersAreCleared(t *testing.T) {
	cache := t.TempDir()
	useCBRCache(t, cache)
	oldMax := cbrCacheMaxBytes.Load()
	cbrCacheMaxBytes.Store(1 << 30)
	defer func() { cbrCacheMaxBytes.Store(oldMax) }()
	long := time.Now().Add(-2 * time.Hour)
	for name, stays := range map[string]bool{
		"0123456789ab_Saga_001":         false,
		"pdf_0123456789abcdef_Saga_001": false,
		"0123456789ac_Being_unpacked":   true,
		"0123456789ad_Just_now":         true,
		"avif":                          true, // a decoder's own
	} {
		dir := filepath.Join(cache, name)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, ".raw_000000.jpg"), []byte("x"), 0o644)
		if name != "0123456789ad_Just_now" {
			os.Chtimes(dir, long, long)
		}
		unlock := func() {}
		if name == "0123456789ac_Being_unpacked" {
			unlock = lockExtraction(dir)
		}
		EvictCBRCache()
		unlock()
		if _, err := os.Stat(dir); (err == nil) != stays {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReaderThatTripsIsADamagedComic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.cbz")
	write(t, path, []byte("x"))
	err := func() (err error) {
		defer caught(path, &err)
		var pages []int
		_ = pages[len(path)]
		return nil
	}()
	if err == nil || Problem(path, err) != Damaged {
		t.Errorf("%v: %q", err, Problem(path, err))
	}
}

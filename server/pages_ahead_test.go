package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
)

// lateComic is a comic of 20 pages on a drive that takes its time.
type lateComic struct {
	archive.Reader
	wait  time.Duration
	reads [20]atomic.Int64
	fails atomic.Int64 // so many reads fail first
}

func (c *lateComic) PageCount() int { return len(c.reads) }
func (c *lateComic) Close() error   { return nil }
func (c *lateComic) PageAt(i int) (io.ReadCloser, string, error) {
	if i >= len(c.reads) {
		return nil, "", errors.New("no such page")
	}
	c.reads[i].Add(1)
	time.Sleep(c.wait)
	if c.fails.Add(-1) >= 0 {
		return nil, "", errors.New("away")
	}
	return io.NopCloser(bytes.NewReader([]byte(fmt.Sprintf("page %d", i)))), "image/png", nil
}

func openSlow(t *testing.T, wait time.Duration) (*cachedArchive, *lateComic) {
	t.Helper()
	was := slowPage
	slowPage = 10 * time.Millisecond
	comic := &lateComic{wait: wait}
	c := &cachedArchive{path: t.TempDir() + "/comic.cbz", reader: comic, users: 1}
	t.Cleanup(func() {
		for range 200 {
			archiveMu.Lock()
			users := c.users
			archiveMu.Unlock()
			if users == 1 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		archiveMu.Lock()
		c.dropLocked()
		archiveMu.Unlock()
		if held := aheadHeld.Load(); held != 0 {
			t.Errorf("%d bytes are still counted as held", held)
		}
		slowPage = was
	})
	return c, comic
}

func read(t *testing.T, c *cachedArchive, i int) time.Duration {
	t.Helper()
	began := time.Now()
	data, kind, err := c.page(context.Background(), i)
	if err != nil || string(data) != fmt.Sprintf("page %d", i) || kind != "image/png" {
		t.Errorf("page %d: %q %s %v", i, data, kind, err)
	}
	took := time.Since(began)
	c.readAhead()
	return took
}

func TestNextPagesAreReadyOnASlowDrive(t *testing.T) {
	c, comic := openSlow(t, 30*time.Millisecond)
	read(t, c, 0)
	time.Sleep(300 * time.Millisecond) // someone looks at it
	for i := 1; i < 5; i++ {
		if took := read(t, c, i); took > 15*time.Millisecond {
			t.Errorf("page %d took %v", i, took)
		}
	}
	time.Sleep(300 * time.Millisecond)
	for i := range comic.reads {
		want := int64(1)
		if i > 4+pagesAheadOf {
			want = 0 // not the whole comic
		}
		if n := comic.reads[i].Load(); n != want {
			t.Errorf("page %d was read %d times, want %d", i, n, want)
		}
	}
	read(t, c, 19) // the end, far past what is ready
	time.Sleep(50 * time.Millisecond)
	c.ahead.mu.Lock()
	if len(c.ahead.pages) != 0 {
		t.Errorf("%d pages passed by are kept", len(c.ahead.pages))
	}
	c.ahead.mu.Unlock()
}

func TestAFastDriveIsntReadAhead(t *testing.T) {
	c, comic := openSlow(t, 0)
	read(t, c, 0)
	time.Sleep(50 * time.Millisecond)
	if comic.reads[1].Load() != 0 {
		t.Error("the next page was read")
	}
}

// Several ask for one page at the same moment, as it is on its way.
func TestAPageOnItsWayIsReadOnce(t *testing.T) {
	c, comic := openSlow(t, 40*time.Millisecond)
	var all sync.WaitGroup
	for n := range 12 {
		all.Go(func() {
			time.Sleep(time.Duration(n) * time.Millisecond)
			read(t, c, n%2)
		})
	}
	all.Wait()
	if a, b := comic.reads[0].Load(), comic.reads[1].Load(); a != 1 || b != 1 {
		t.Errorf("read %d and %d times", a, b)
	}
}

// A page that couldn't be read ahead is tried again for who asks for it.
func TestAFailedPageIsTriedAgain(t *testing.T) {
	c, comic := openSlow(t, 30*time.Millisecond)
	read(t, c, 0)
	comic.fails.Store(1)
	time.Sleep(20 * time.Millisecond) // page 1 is on its way, and will fail
	read(t, c, 1)
}

func TestWhoLeavesDoesntWait(t *testing.T) {
	c, _ := openSlow(t, 200*time.Millisecond)
	go c.page(context.Background(), 3)
	time.Sleep(20 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	began := time.Now()
	if _, _, err := c.page(ctx, 3); err == nil || time.Since(began) > 100*time.Millisecond {
		t.Errorf("%v after %v", err, time.Since(began))
	}
	time.Sleep(250 * time.Millisecond)
}

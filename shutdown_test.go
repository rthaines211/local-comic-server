package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// Told to stop while devices save places, a scan runs and an app follows the
// events, the server is gone before the Mac app would kill it, and the library
// file by itself has all it said was saved.
func TestStopFinishesWhatIsBeingSaved(t *testing.T) {
	s := newRealServer(t)
	var ids []string
	for i := range 60 {
		name := fmt.Sprintf("Series %02d/Series %02d 001.cbz", i, i)
		s.write(filepath.Join("Comics", name), zipComic(comicPage(i), comicPage(i+100)))
		ids = append(ids, store.PathToID(name))
	}
	s.start()
	s.ready()
	s.scan()
	for round := range 4 {
		if round > 0 {
			s.start()
			s.ready()
		}
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://127.0.0.1:%d/admin/events", s.port), nil)
		events, err := (&http.Client{}).Do(req)
		if err != nil || events.StatusCode != 200 {
			t.Fatalf("events: %v %v", events, err)
		}
		s.ask("POST", "/library/refresh", "")
		saved := make([]int, len(ids)) // the last read_at it said yes to
		places := atomic.Int32{}
		stop := make(chan struct{})
		var busy sync.WaitGroup
		for w := range 6 {
			busy.Go(func() {
				for n := 1; ; n++ {
					select {
					case <-stop:
						return
					default:
					}
					i := (w + 6*n) % len(ids)
					at := (round+1)*1_000_000 + n
					code, _ := s.ask("PUT", "/reading/"+ids[i], fmt.Sprintf(`{"current_page":1,"total_pages":2,"read_at":%d}`, at))
					if code == 200 {
						if saved[i] == 0 {
							places.Add(1)
						}
						saved[i] = at
					} else {
						time.Sleep(time.Millisecond)
					}
				}
			})
		}
		time.Sleep(time.Duration(100+100*round) * time.Millisecond)
		// A slow computer needs longer to save enough to lose.
		for end := time.Now().Add(20 * time.Second); places.Load() < 10 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		told := time.Now()
		s.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.exited:
		case <-time.After(20 * time.Second):
			t.Fatal("it doesn't stop")
		}
		took := time.Since(told)
		close(stop)
		busy.Wait()
		cancel()
		events.Body.Close()
		if code := s.cmd.ProcessState.ExitCode(); code != 0 {
			t.Errorf("exit code %d:\n%s", code, s.out)
		}
		s.cmd = nil
		if took > 2500*time.Millisecond {
			t.Errorf("it took %v to stop", took)
		}
		t.Logf("round %d: stopped in %v", round, took)
		if !strings.Contains(s.out.String(), "stopped, the library is saved") {
			t.Errorf("log:\n%s", s.out)
		}
		if fi, err := os.Stat(s.path("gutter.db-wal")); err == nil && fi.Size() > 0 {
			t.Errorf("%d bytes are in the -wal file", fi.Size())
		}
		b, err := os.ReadFile(s.path("gutter.db"))
		if err != nil {
			t.Fatal(err)
		}
		alone := filepath.Join(t.TempDir(), "alone.db")
		if err := os.WriteFile(alone, b, 0o600); err != nil {
			t.Fatal(err)
		}
		db, err := store.NewStore(alone)
		if err != nil {
			t.Fatal(err)
		}
		some := 0
		for i, at := range saved {
			if at == 0 {
				continue
			}
			some++
			var kept int
			if err := db.DB().QueryRow(`SELECT read_at FROM reading_progress WHERE comic_id = ?`, ids[i]).Scan(&kept); err != nil || kept < at {
				t.Errorf("round %d: place %d of comic %d is lost, it has %d: %v", round, at, i, kept, err)
			}
		}
		db.Close()
		if some < 10 {
			t.Errorf("round %d: only %d places were saved: this tests nothing", round, some)
		}
	}
}

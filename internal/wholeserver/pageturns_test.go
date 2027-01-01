//go:build linux

package wholeserver

import (
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// How long someone waits for the next page of a comic on a slow network drive,
// turning a page each second and then flipping fast. LCS_SERVER names an older
// program to compare with. No copy is made here (reading_copies_max_gb: 0), as in
// the first minute of a large comic.
func TestPageTurnsOnASlowDrive(t *testing.T) {
	if testing.Short() {
		t.Skip("takes half a minute")
	}
	real, data := t.TempDir(), t.TempDir()
	dir := filepath.Join(real, "Saga")
	os.MkdirAll(dir, 0o755)
	var es []entry
	scan := make([]byte, 1500<<10) // as large as a good scan, and no zip makes it smaller
	r := rand.NewChaCha8([32]byte{})
	for i := range 40 {
		r.Read(scan)
		es = append(es, entry{fmt.Sprintf("%03d.jpg", i), slices.Concat(bigPage(i, 1000, 1500), scan)})
	}
	os.WriteFile(filepath.Join(dir, "Saga 001.cbz"), zipped(t, es...), 0o644)
	t.Logf("a page is %d KB", len(es[0].data)>>10)
	_, slow := slowly(t, real, 15*time.Millisecond)
	path, err := build()
	if err != nil {
		t.Fatal(err)
	}
	s := run(t, path, data, map[string]any{"reading_copies_max_gb": 0}, slow)
	s.scan(t, time.Minute)
	id := url.PathEscape(s.library(t)[0].ID)
	page := func(i int) time.Duration {
		began := time.Now()
		if status, _, body := s.ask(t, fmt.Sprintf("/comics/%s/pages/%d", id, i)); status != 200 || len(body) != len(es[i].data) {
			t.Fatalf("page %d: %d, %d bytes", i, status, len(body))
		}
		return time.Since(began)
	}
	first := page(0)
	again := []time.Duration{page(0)} // pages the server surely has: what sending one takes here
	var calm, fast []time.Duration
	for i := 1; i < 13; i++ {
		time.Sleep(time.Second)
		calm = append(calm, page(i))
		again = append(again, page(i))
	}
	for i := 13; i < 40; i++ {
		time.Sleep(100 * time.Millisecond)
		fast = append(fast, page(i))
	}
	slices.Sort(calm)
	slices.Sort(fast)
	slices.Sort(again)
	t.Logf("the first page %v; a page a second: half within %v, the slowest %v; fast: half within %v, the slowest %v",
		first.Round(time.Millisecond), calm[len(calm)/2].Round(time.Millisecond), calm[len(calm)-1].Round(time.Millisecond),
		fast[len(fast)/2].Round(time.Millisecond), fast[len(fast)-1].Round(time.Millisecond))
	// What the drive adds to a page, without the sending, which a busy machine makes slow too:
	// GitHub's once took 120 ms to send a page that was ready.
	sent := again[len(again)/2]
	t.Logf("a page it just sent: half within %v", sent.Round(time.Millisecond))
	if os.Getenv("LCS_SERVER") == "" && calm[len(calm)/2]-sent > (first-sent)/2 {
		t.Errorf("the next page isn't ready: %v, the first took %v, one it just sent %v", calm[len(calm)/2], first, sent)
	}
}

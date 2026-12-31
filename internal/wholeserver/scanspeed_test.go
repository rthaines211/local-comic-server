//go:build linux

package wholeserver

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	speedComics = 10000
	speedSeries = 400
	speedWait   = time.Millisecond // before each answer of the drive
)

// What a scan may ask of a slow drive for each comic, and how long it may take.
// The limits are a little above what was measured (docs/SCAN-SPEED.md): a change
// that goes over one makes every scan of a network drive slower, so find out why
// before you raise it. The time has more room, because GitHub's machines differ.
const (
	firstOpens = 2.4
	firstReads = 4.0
	firstLooks = 3.0
	firstTime  = 90 * time.Second

	againLooks = 0.5
	againOpens = 0.01
	againTime  = 30 * time.Second
)

// TestScanSpeed scans 10,000 comics on a drive as slow as one on the network,
// and then again with nothing changed. It takes about a minute, so it runs only
// when asked: SCAN_SPEED=1 go test ./internal/wholeserver -run ScanSpeed -v
// It needs Linux and root, for the drive.
func TestScanSpeed(t *testing.T) {
	if os.Getenv("SCAN_SPEED") == "" {
		t.Skip("only with SCAN_SPEED=1")
	}
	dir := t.TempDir()
	makeComics(t, dir)
	drive, at := slowly(t, dir, speedWait)
	srv := start(t, t.TempDir(), at)

	// An empty library is scanned at the start.
	began, before := time.Now(), drive.asked()
	srv.settle(t, 2*firstTime, func(st scanStatus) bool {
		return !st.IsScanning && !st.PipelineRunning && !st.LastScanAt.IsZero()
	})
	took := time.Since(began)
	if n := len(srv.library(t)); n != speedComics {
		t.Fatalf("the library has %d comics, want %d", n, speedComics)
	}
	// A scan leaves the titles and dates it has no time for to the next one.
	first := drive.asked().since(before)
	var again asked
	var tookAgain time.Duration
	for range 4 {
		time.Sleep(1500 * time.Millisecond) // what the system still knows of the drive is old by then
		began, before = time.Now(), drive.asked()
		srv.scan(t, 2*firstTime)
		tookAgain, again = time.Since(began), drive.asked().since(before)
		if again.opens <= againOpens*speedComics {
			break
		}
		first.opens += again.opens
		first.reads += again.reads
		first.readBytes += again.readBytes
		say(t, "the scan after it still had to read some", tookAgain, again)
	}
	say(t, "first scan", took, first)
	say(t, "scan with nothing new", tookAgain, again)

	most := func(what string, n int64, limit float64) {
		t.Helper()
		if each := float64(n) / speedComics; each > limit {
			t.Errorf("%s: %.2f for each comic, over %.2f", what, each, limit)
		}
	}
	most("the first scan opened files", first.opens, firstOpens)
	most("the first scan read files", first.reads, firstReads)
	most("the first scan looked at files", first.looks, firstLooks)
	most("a scan with nothing new opened files", again.opens, againOpens)
	most("a scan with nothing new looked at files", again.looks, againLooks)
	if took > firstTime {
		t.Errorf("the first scan took %v, over %v", took, firstTime)
	}
	if tookAgain > againTime {
		t.Errorf("a scan with nothing new took %v, over %v", tookAgain, againTime)
	}
}

// say puts a measurement in the test's log and on the page GitHub has for the run.
func say(t *testing.T, what string, took time.Duration, a asked) {
	line := fmt.Sprintf("%s: %.1f s for %d comics (%.0f a second); for each comic %.2f looks, %.2f opens, %.2f reads (%.0f KB), and %d folder lists in all",
		what, took.Seconds(), speedComics, speedComics/took.Seconds(), float64(a.looks)/speedComics, float64(a.opens)/speedComics,
		float64(a.reads)/speedComics, float64(a.readBytes)/speedComics/1024, a.lists)
	t.Log(line)
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintln(f, "- "+line)
			f.Close()
		}
	}
}

// makeComics fills dir with comics that are nearly all empty space, so that they
// take up little and still have to be read as large ones are: a bit here and a
// bit there.
func makeComics(t *testing.T, dir string) {
	t.Helper()
	at := time.Now().Add(-48 * time.Hour)
	space := make([]byte, 400<<10)
	one := picture(1)
	// 20 words make 400 names.
	words := strings.Fields("Amber Brave Copper Distant Electric Fallen Golden Hidden Iron Jade Kind Lonely Midnight Northern Orange Paper Quiet Red Silver Tiny")
	for i := range speedComics {
		n := i % speedSeries
		series := "The " + words[n%len(words)] + " " + words[n/len(words)]
		path := filepath.Join(dir, series+" (2001)", fmt.Sprintf("%s %03d (2001).cbz", series, i/speedSeries+1))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		for p := range 4 {
			w, _ := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%03d.jpg", p+1), Method: zip.Store})
			w.Write(one)
			fmt.Fprint(w, i, p) // no two are the same
			w.Write(space)
		}
		w, _ := zw.Create("ComicInfo.xml")
		fmt.Fprintf(w, "<ComicInfo><Series>%s</Series><Number>%d</Number><Writer>A. Writer</Writer></ComicInfo>", series, i/speedSeries+1)
		zw.Close()
		if err := writeWithHoles(path, b.Bytes()); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, at, at)
	}
}

func writeWithHoles(path string, data []byte) error {
	const block = 4096
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	empty := make([]byte, block)
	for at := 0; at < len(data); at += block {
		part := data[at:min(at+block, len(data))]
		if !bytes.Equal(part, empty[:len(part)]) {
			if _, err := f.WriteAt(part, int64(at)); err != nil {
				return err
			}
		}
	}
	return f.Truncate(int64(len(data)))
}

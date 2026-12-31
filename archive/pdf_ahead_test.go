package archive

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/internal/testpdf"
)

func openTestPDF(t *testing.T, pages int) *PDFReader {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.pdf")
	var ps []testpdf.Page
	for range pages {
		ps = append(ps, testpdf.Page{W: 100, H: 150, R: 1})
	}
	testpdf.Write(t, path, ps...)
	r, err := OpenPDF(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func drawn(r *PDFReader) (out []int) {
	for i := range r.sizes {
		if r.isKept(i) {
			out = append(out, i)
		}
	}
	return out
}

func aheadEnds(t *testing.T, r *PDFReader) {
	t.Helper()
	for range 3000 {
		r.aheadMu.Lock()
		busy := r.drawing
		r.aheadMu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("still drawing ahead")
}

func TestPDFDrawsTwoAhead(t *testing.T) {
	usePageCache(t)
	r := openTestPDF(t, 7)
	is := func(want ...int) {
		t.Helper()
		aheadEnds(t, r)
		got := drawn(r)
		if len(got) != len(want) {
			t.Fatalf("drawn %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("drawn %v, want %v", got, want)
			}
		}
	}
	pageImage(t, r, 0)
	is(0) // a cover or a preview draws nothing else
	r.DrawAhead(0)
	is(0, 1, 2) // and then it stops
	r.DrawAhead(1)
	is(0, 1, 2, 3)
	r.DrawAhead(5)
	is(0, 1, 2, 3, 6)
	r.DrawAhead(6)
	is(0, 1, 2, 3, 6)

	// The next page comes from what was drawn, also without the file.
	if err := os.Remove(r.path); err != nil {
		t.Fatal(err)
	}
	if !isRed(pageImage(t, r, 2)) {
		t.Error("not the page")
	}
	r.DrawAhead(2) // a drive that is gone ends it
	is(0, 1, 2, 3, 6)
}

func TestPDFAheadLetsOthersGoFirst(t *testing.T) {
	usePageCache(t)
	r := openTestPDF(t, 6)
	pdfSlots.enter(false) // someone draws
	r.DrawAhead(0)
	asked := make(chan bool)
	go func() {
		rc, _, err := r.PageAt(4)
		if err == nil {
			rc.Close()
		}
		asked <- err == nil && !r.isKept(1)
	}()
	for waiting := 0; waiting == 0; time.Sleep(time.Millisecond) {
		pdfSlots.mu.Lock()
		waiting = pdfSlots.asked
		pdfSlots.mu.Unlock()
	}
	pdfSlots.leave()
	if !<-asked {
		t.Error("the page asked for waited for one drawn ahead")
	}
	aheadEnds(t, r)
	if !r.isKept(1) || !r.isKept(2) {
		t.Errorf("drawn %v", drawn(r))
	}
}

func TestPDFAheadGivesUpWhenLate(t *testing.T) {
	usePageCache(t)
	r := openTestPDF(t, 4)
	pdfSlots.enter(false)
	r.DrawAhead(0)
	r.aheadMu.Lock()
	r.aheadAt = time.Now().Add(-time.Minute) // a long line
	r.aheadMu.Unlock()
	pdfSlots.leave()
	aheadEnds(t, r)
	if got := drawn(r); len(got) != 0 {
		t.Errorf("drawn %v long after the reading", got)
	}
}

// A page asked for while it is being drawn isn't drawn twice.
func TestPDFPageDrawnOnce(t *testing.T) {
	usePageCache(t)
	r := openTestPDF(t, 1)
	pdfSlots.enter(false)
	got := make(chan byte)
	go func() {
		rc, _, err := r.PageAt(0)
		if err != nil {
			t.Error(err)
			got <- 0
			return
		}
		defer rc.Close()
		b := make([]byte, 1)
		rc.Read(b)
		got <- b[0]
	}()
	for waiting := 0; waiting == 0; time.Sleep(time.Millisecond) {
		pdfSlots.mu.Lock()
		waiting = pdfSlots.asked
		pdfSlots.mu.Unlock()
	}
	if err := cachePDFPage(r.dir, filepath.Join(r.dir, pdfPageName(0)), []byte("k")); err != nil {
		t.Fatal(err)
	}
	pdfSlots.leave()
	if b := <-got; b != 'k' {
		t.Error("drawn again")
	}
}

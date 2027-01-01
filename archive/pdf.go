package archive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	pdfiumerrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

// PDF pages are drawn by PDFium (Google's PDF engine, BSD), compiled to
// WebAssembly and run by wazero inside this binary: no system package, no
// dylib to sign, and a hostile PDF is confined to a sandbox that sees nothing
// but the bytes we hand it. Licenses: LICENSE-pdfium.txt.
//
// wazero compiles PDFium to machine code on first use (about 5 s, then kept
// in the cache folder) and a page then takes 0.1-0.8 s. Where that isn't
// allowed (pdfJITAllowed) PDFium is interpreted: it works, but a page takes
// anything from 3 s to 40 s.

const (
	// MaxPDFBytes is the largest PDF opened: PDFium's file API counts in 32
	// bits, and past 2 GiB its offsets can go negative.
	MaxPDFBytes = 1<<31 - 1
	maxPDFPages = 10000

	// A page is drawn 2048 px wide (a spread 3072 px high), which is what
	// digital comics are sold at and what an iPad can show.
	pdfPageWidth    = 2048
	pdfSpreadHeight = 3072
	pdfMaxSide      = 12000
	pdfMaxPixels    = 16 << 20
	pdfJPEGQuality  = 90

	// PDFZoom is how many times larger SharpPageAt draws a page than PageAt.
	PDFZoom        = 2
	pdfSharpPixels = 26 << 20 // 100 MB to draw on

	pdfMaxRenders  = 1    // at once. Two are a third faster but take 0.9 GB, too much for a small box
	pdfMaxStuck    = 8    // given up on (see withPDF)
	pdfMemoryPages = 8192 // 64 KiB each: 512 MiB

	pdfOpenTimeout   = 25 * time.Second
	pdfRenderTimeout = 90 * time.Second
	// PDFTimeout is the longest opening a PDF and drawing a page can take.
	PDFTimeout = pdfOpenTimeout + pdfRenderTimeout
)

// ErrPDF marks a PDF this server can't show (damaged, password-protected, too
// big), as opposed to a file that couldn't be read.
var ErrPDF = errors.New("can't show this PDF")

// PDFReader serves a PDF's pages as JPEGs, drawn when asked for, or a
// little ahead (DrawAhead), and kept in the page cache (the CBR one: same folder, size limit and eviction). Its
// methods can run side by side.
type PDFReader struct {
	path  string
	sizes [][2]int // pixels, per page
	dir   string   // "" without a cache

	aheadMu sync.Mutex
	ahead   int       // the page the drawing ahead starts from
	aheadAt time.Time // when that page was read
	drawing bool      // ahead
}

var pdfPool = sync.OnceValues(func() (pdfium.Pool, error) {
	wazeroReady()
	rc := wazero.NewRuntimeConfig()
	if !pdfJITAllowed() {
		log.Print("pdf: machine code not allowed here, drawing pages the slow way")
		rc = wazero.NewRuntimeConfigInterpreter()
	}
	rc = rc.
		WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
		WithMemoryLimitPages(pdfMemoryPages)
	if cbrCacheDir != "" {
		// The evictor only removes folders with an .extracted marker.
		if c, err := wazero.NewCompilationCacheWithDir(filepath.Join(cbrCacheDir, "pdfium")); err == nil {
			rc = rc.WithCompilationCache(c)
		} else {
			log.Printf("pdf: no compile cache: %v", err)
		}
	}
	return webassembly.Init(webassembly.Config{
		Context: experimental.WithCompilationWorkers(context.Background(), min(4, runtime.NumCPU())),
		MaxIdle: 1, MaxTotal: pdfMaxRenders + pdfMaxStuck,
		RuntimeConfig: rc,
		FSConfig:      wazero.NewFSConfig(), // no folders: the default mounts /
		Stdout:        io.Discard, Stderr: io.Discard,
	})
})

// PreparePDF gets the PDF engine ready. The first call on a new install
// compiles it, which takes seconds; later ones return at once.
func PreparePDF() { _, _ = pdfPool() } // an error comes back from every OpenPDF

var (
	pdfSlots = newPDFQueue(pdfMaxRenders)
	pdfStuck sync.Map // pdfKey of a PDF that ran out of time
)

func pdfKey(path string, fi os.FileInfo) string {
	return fmt.Sprintf("%s|%d|%d", path, fi.Size(), fi.ModTime().UnixNano())
}

// pdfQueue lets in a few at a time. Someone waits for what was asked for, so
// drawing ahead gets its turn only when nothing else is in line.
type pdfQueue struct {
	mu    sync.Mutex
	turn  sync.Cond
	free  int
	asked int // in line, without the ones drawing ahead
}

func newPDFQueue(slots int) *pdfQueue {
	q := &pdfQueue{free: slots}
	q.turn.L = &q.mu
	return q
}

func (q *pdfQueue) enter(ahead bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !ahead {
		q.asked++
	}
	for q.free == 0 || ahead && q.asked > 0 {
		q.turn.Wait()
	}
	if !ahead {
		q.asked--
	}
	q.free--
	q.turn.Broadcast() // with a slot left, one drawing ahead may go now
}

func (q *pdfQueue) leave() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.free++
	q.turn.Broadcast()
}

// withPDF opens the PDF at path and calls fn with it, when its turn comes.
func withPDF(path string, timeout time.Duration, fn func(pdfium.Pdfium, references.FPDF_DOCUMENT) error) error {
	return withPDFTurn(path, timeout, false, func() bool { return false }, fn)
}

// errPDFDone is withPDFTurn's answer when done said so.
var errPDFDone = errors.New("done by someone else")

// withPDFTurn is withPDF for a page: with ahead it lets everyone else go first,
// and when its turn has come it asks done whether there is still something to do.
// After timeout it gives
// up on the file until it changes or the server restarts.
//
// ponytail: giving up doesn't stop the drawing, which keeps a core busy until
// it's done. wazero can stop one (WithCloseOnContextDone), but that makes every
// page 3-4 times slower. If PDFs built to hang turn up, draw in a child process.
func withPDFTurn(path string, timeout time.Duration, ahead bool, done func() bool, fn func(pdfium.Pdfium, references.FPDF_DOCUMENT) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	handedOver := false
	defer func() {
		if !handedOver {
			f.Close()
		}
	}()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() > MaxPDFBytes {
		return fmt.Errorf("%w: %w: over 2 GB", ErrPDF, ErrTooLarge)
	}
	pool, err := pdfPool()
	if err != nil {
		return fmt.Errorf("%w: %w", errPDFEngine, err)
	}
	pdfSlots.enter(ahead)
	defer pdfSlots.leave()
	if done() {
		return errPDFDone
	}
	key := pdfKey(path, fi)
	if _, stuck := pdfStuck.Load(key); stuck {
		return fmt.Errorf("%w: %w before", ErrPDF, ErrSlow)
	}
	inst, err := pool.GetInstance(time.Second) // only waits when pdfMaxStuck are stuck
	if err != nil {
		return fmt.Errorf("%w: %w", errPDFEngine, err)
	}

	in := &pdfFile{f: f}
	ended := make(chan error, 1)
	handedOver = true
	go func() {
		defer f.Close() // not before PDFium has stopped reading
		defer inst.Close()
		ended <- func() (err error) {
			defer func() { // PDFium crashed
				if p := recover(); p != nil {
					err = fmt.Errorf("%w: %v", ErrPDF, p)
				}
			}()
			doc, err := inst.OpenDocument(&requests.OpenDocument{FileReader: in, FileReaderSize: fi.Size()})
			if errors.Is(err, pdfiumerrors.ErrPassword) || errors.Is(err, pdfiumerrors.ErrSecurity) {
				return fmt.Errorf("%w: %w", ErrPDF, ErrLocked)
			}
			if err != nil {
				return fmt.Errorf("%w: %v", ErrPDF, err)
			}
			return fn(inst, doc.Document)
		}()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err = <-ended:
		// A drive that went away mid-read looks like a damaged PDF from inside.
		if in.err != nil {
			return in.err
		}
		return err
	case <-timer.C:
		pdfStuck.Store(key, true)
		log.Printf("pdf: %s took over %s, giving up on it", path, timeout)
		go func() {
			<-ended
			if in.err != nil || in.waited > timeout/2 {
				pdfStuck.Delete(key) // the drive was slow or away, not the page
			}
		}()
		return fmt.Errorf("%w: %w (%s)", ErrPDF, ErrSlow, timeout)
	}
}

// pdfFile remembers a failed read, which PDFium reports as a damaged file, and
// the time spent waiting for the drive.
type pdfFile struct {
	f      io.ReadSeeker
	err    error
	waited time.Duration
}

func (p *pdfFile) Read(b []byte) (int, error) {
	start := time.Now()
	n, err := p.f.Read(b)
	p.waited += time.Since(start)
	if err != nil && err != io.EOF {
		p.err = err
	}
	return n, err
}

func (p *pdfFile) Seek(off int64, whence int) (int64, error) { return p.f.Seek(off, whence) }

// OpenPDF reads the page count and sizes; it draws nothing.
func OpenPDF(path string) (*PDFReader, error) {
	r := &PDFReader{path: path}
	err := withPDF(path, pdfOpenTimeout, func(p pdfium.Pdfium, doc references.FPDF_DOCUMENT) error {
		n, err := p.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrPDF, err)
		}
		if n.PageCount < 1 {
			return fmt.Errorf("%w: %w", ErrPDF, ErrEmpty)
		}
		if n.PageCount > maxPDFPages {
			return fmt.Errorf("%w: %w: %d pages", ErrPDF, ErrTooLarge, n.PageCount)
		}
		r.sizes = make([][2]int, n.PageCount)
		for i := range r.sizes {
			s, err := p.FPDF_GetPageSizeByIndex(&requests.FPDF_GetPageSizeByIndex{Document: doc, Index: i})
			if err != nil {
				continue // a damaged page: the others still open
			}
			r.sizes[i] = pdfPixels(s.Width, s.Height)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("opening pdf: %w", err)
	}
	if cbrCacheDir != "" {
		fi, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		// Unlike a CBR's, the key follows the file's content: a replaced PDF
		// must not show the old one's pages.
		h := sha256.Sum256(fmt.Appendf(nil, "%s|%dx%d", pdfKey(path, fi), pdfPageWidth, pdfSpreadHeight))
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		r.dir = filepath.Join(cbrCacheDir, fmt.Sprintf("pdf_%x_%s", h[:8], sanitizeName(base)))
	}
	return r, nil
}

// pdfPixels is the size a page of w x h points is drawn at; zero for a page
// with no size.
func pdfPixels(w, h float64) [2]int {
	if !(w > 0 && h > 0) || math.IsInf(w, 0) || math.IsInf(h, 0) {
		return [2]int{}
	}
	scale := pdfPageWidth / w
	if w > h {
		scale = pdfSpreadHeight / h
	}
	scale = min(scale, pdfMaxSide/w, pdfMaxSide/h, math.Sqrt(pdfMaxPixels/(w*h)))
	return [2]int{max(1, int(math.Round(w*scale))), max(1, int(math.Round(h*scale)))}
}

func (r *PDFReader) PageCount() int { return len(r.sizes) }

// PageNames invents entry names: a PDF's pages have none.
func (r *PDFReader) PageNames() []string {
	out := make([]string, len(r.sizes))
	for i := range out {
		out[i] = pdfPageName(i)
	}
	return out
}

func pdfPageName(i int) string { return fmt.Sprintf("page_%05d.jpg", i+1) }

// PageSize is the pixel size PageAt's image will have, without drawing it.
func (r *PDFReader) PageSize(index int) (w, h int) {
	if index < 0 || index >= len(r.sizes) {
		return 0, 0
	}
	return r.sizes[index][0], r.sizes[index][1]
}

func (r *PDFReader) PageAt(index int) (io.ReadCloser, string, error) {
	return r.pageAt(index, 1)
}

// SharpPageAt is PageAt drawn PDFZoom times larger, for someone who looks at the
// page up close. A page that is very large already is less than that, or the same.
func (r *PDFReader) SharpPageAt(index int) (io.ReadCloser, string, error) {
	return r.pageAt(index, PDFZoom)
}

func (r *PDFReader) pageAt(index, zoom int) (io.ReadCloser, string, error) {
	if index < 0 || index >= len(r.sizes) {
		return nil, "", fmt.Errorf("page index %d out of range (0-%d)", index, len(r.sizes)-1)
	}
	size, name := r.sizes[index], pdfPageName(index)
	if zoom > 1 {
		if sharp := pdfSharper(size, zoom); sharp != size {
			size, name = sharp, fmt.Sprintf("page_%05d_%dx.jpg", index+1, zoom)
		}
	}
	for {
		if f := r.kept(name); f != nil {
			return f, "image/jpeg", nil
		}
		data, err := r.render(index, size, name, false)
		if errors.Is(err, errPDFDone) {
			continue // it was being drawn already, and is kept now
		}
		if err != nil {
			return nil, "", fmt.Errorf("drawing page %d: %w", index, err)
		}
		return io.NopCloser(bytes.NewReader(data)), "image/jpeg", nil
	}
}

// pdfSharper is size zoom times larger, or as much of that as there is room for.
func pdfSharper(size [2]int, zoom int) [2]int {
	w, h := float64(size[0]), float64(size[1])
	if w == 0 || h == 0 {
		return size
	}
	by := min(float64(zoom), pdfMaxSide/w, pdfMaxSide/h, math.Sqrt(pdfSharpPixels/(w*h)))
	if by <= 1 {
		return size
	}
	return [2]int{int(math.Round(w * by)), int(math.Round(h * by))}
}

// kept opens a page that was drawn before, or returns nil.
func (r *PDFReader) kept(name string) *os.File {
	if r.dir == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(r.dir, name))
	if err != nil || !r.has(name) {
		if err == nil {
			f.Close()
		}
		return nil
	}
	now := time.Now()
	os.Chtimes(filepath.Join(r.dir, ".extracted"), now, now) // last used, for eviction
	return f
}

func (r *PDFReader) isKept(index int) bool { return r.has(pdfPageName(index)) }

func (r *PDFReader) has(name string) bool {
	if r.dir == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(r.dir, name))
	return err == nil && fi.Size() > 0 // a power cut can leave an empty one
}

// pdfAhead is how many pages after the one being read are drawn unasked.
const pdfAhead = 2

// pdfAheadFor is how long after a page was read the ones after it are still
// drawn. They can wait longer than that for their turn, in a scan of many PDFs.
const pdfAheadFor = 30 * time.Second

// DrawAhead says that someone reads page index, and draws the next pdfAhead
// pages in the background, so that they are ready when that person turns to
// them. Only those: nothing is read any more soon after the reading stops. After
// a jump to elsewhere, the pages there are next.
func (r *PDFReader) DrawAhead(index int) {
	if r.dir == "" {
		return // nowhere to keep them
	}
	r.aheadMu.Lock()
	defer r.aheadMu.Unlock()
	r.ahead, r.aheadAt = index, time.Now()
	if r.drawing {
		return // it goes on from here by itself
	}
	r.drawing = true
	go func() {
		from, next := -1, 0
		for {
			r.aheadMu.Lock()
			if from != r.ahead {
				from, next = r.ahead, r.ahead+1
			}
			for next <= from+pdfAhead && r.isKept(next) {
				next++
			}
			if next > from+pdfAhead || next >= len(r.sizes) {
				r.drawing = false
				r.aheadMu.Unlock()
				return
			}
			r.aheadMu.Unlock()
			// An error is told to whoever turns to the page.
			_, _ = r.render(next, r.sizes[next], pdfPageName(next), true)
			next++
		}
	}()
}

// render draws a page at size and keeps it as name. It answers errPDFDone when someone else kept
// it while this one waited for its turn, or it is too late to draw it ahead.
func (r *PDFReader) render(index int, size [2]int, name string, ahead bool) ([]byte, error) {
	if size[0] == 0 {
		return nil, fmt.Errorf("%w: page has no size", ErrPDF)
	}
	var data []byte
	done := func() bool { return r.has(name) }
	if ahead {
		done = func() bool {
			r.aheadMu.Lock()
			late := time.Since(r.aheadAt) > pdfAheadFor
			r.aheadMu.Unlock()
			return late || r.has(name)
		}
	}
	err := withPDFTurn(r.path, pdfRenderTimeout, ahead, done, func(p pdfium.Pdfium, doc references.FPDF_DOCUMENT) error {
		res, err := p.RenderToFile(&requests.RenderToFile{
			RenderPageInPixels: &requests.RenderPageInPixels{
				Page:  requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: index}},
				Width: size[0], Height: size[1],
			},
			OutputFormat:  requests.RenderToFileOutputFormatJPG,
			OutputTarget:  requests.RenderToFileOutputTargetBytes,
			OutputQuality: pdfJPEGQuality,
		})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrPDF, err)
		}
		if res.ImageBytes == nil {
			return fmt.Errorf("%w: no image", ErrPDF)
		}
		data = *res.ImageBytes
		if r.dir != "" { // before the next one's turn, who may want this page
			if err := cachePDFPage(r.dir, filepath.Join(r.dir, name), data); err != nil {
				log.Printf("pdf: caching page %d of %s: %v", index, r.path, err) // served all the same
			}
		}
		return nil
	})
	return data, err
}

// cachePDFPage writes a page into the cache folder dir, whose .extracted
// marker makes the evictor count it.
func cachePDFPage(dir, file string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".page-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, ".extracted"), []byte("pdf"), 0o644)
	}
	return err
}

// ComicInfoXML is nil: a PDF has none. Its own title and author are left
// alone, since shops fill them with the exporting program's defaults.
func (r *PDFReader) ComicInfoXML() []byte { return nil }
func (r *PDFReader) Close() error         { return nil }

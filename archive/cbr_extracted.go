package archive

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ExtractedCBRReader serves CBR pages from a pre-extracted cache directory.
// On first access, pages are extracted to disk. Subsequent opens reuse the cache.
type ExtractedCBRReader struct {
	pages    []extractedPage
	comicXML []byte
	cacheDir string
	close    func()
	state    extractState
}

// extractState is what was wrong with an archive when it was unpacked.
type extractState struct {
	Cut     bool    // its end is missing
	Damaged []int   // pages that are empty or have a flaw
	Sizes   []int64 // of the pages' files; nil from an older version

	TooLarge []int    `json:",omitempty"` // those of them that are empty for that
	Names    []string `json:",omitempty"` // of a pack's pages, for the chapters
}

// extractedDir is the name of a folder made by openExtractedCBR or OpenPDF.
// There are others beside them, with what the decoders keep.
var extractedDir = regexp.MustCompile(`^(pdf_)?[0-9a-f]{12,16}_`)

// abandoned reports whether an extraction folder was left half filled when the
// server stopped. Nobody would ever clear it. The caller holds lockExtraction.
func abandoned(extractDir string) bool {
	if !extractedDir.MatchString(filepath.Base(extractDir)) || extractionInUse(extractDir) {
		return false
	}
	if _, err := os.Stat(filepath.Join(extractDir, ".extracted")); !os.IsNotExist(err) {
		return false
	}
	fi, err := os.Stat(extractDir)
	return err == nil && time.Since(fi.ModTime()) > time.Hour // a PDF's has a page before its marker
}

type extractedPage struct {
	path string // absolute path to extracted image file
	name string // original name in archive (for content-type)
}

// cbrCacheDir is the base directory for extracted CBR pages.
// Set by SetCBRCacheDir before opening any CBR files.
var cbrCacheDir string

// cbrCacheMaxBytes is the maximum total size of the CBR cache in bytes.
// Set by SetCBRCacheMaxGB. Zero means unlimited.
var cbrCacheMaxBytes atomic.Int64

// SetCBRCacheDir sets the directory used for CBR page extraction cache.
func SetCBRCacheDir(dir string) {
	evicting.Wait()
	cbrCacheDir = dir
}

// SetCBRCacheMaxGB sets the maximum cache size in gigabytes. It can change while
// comics are read.
func SetCBRCacheMaxGB(gb float64) { cbrCacheMaxBytes.Store(int64(gb * (1 << 30))) }

var cbrExtracting sync.Map // extraction folder -> *sync.Mutex

// lockExtraction keeps others from filling, reading in or clearing an
// extraction folder until the function it returns is called.
func lockExtraction(extractDir string) (unlock func()) {
	mu, _ := cbrExtracting.LoadOrStore(extractDir, new(sync.Mutex))
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

func tryLockExtraction(extractDir string) (unlock func(), ok bool) {
	mu, _ := cbrExtracting.LoadOrStore(extractDir, new(sync.Mutex))
	return mu.(*sync.Mutex).Unlock, mu.(*sync.Mutex).TryLock()
}

// cbrInUse counts the open readers of each extraction folder. The evictor leaves
// those alone: the pages of a comic someone reads would be gone.
var (
	cbrInUseMu sync.Mutex
	cbrInUse   = map[string]int{}
)

// useExtraction keeps an extraction folder until the function it returns is
// called. The caller holds lockExtraction.
func useExtraction(extractDir string) (done func()) {
	cbrInUseMu.Lock()
	defer cbrInUseMu.Unlock()
	cbrInUse[extractDir]++
	return sync.OnceFunc(func() {
		now := time.Now() // read until now, not only opened back then
		os.Chtimes(filepath.Join(extractDir, ".extracted"), now, now)
		cbrInUseMu.Lock()
		defer cbrInUseMu.Unlock()
		if cbrInUse[extractDir]--; cbrInUse[extractDir] == 0 {
			delete(cbrInUse, extractDir)
		}
	})
}

func extractionInUse(extractDir string) bool {
	cbrInUseMu.Lock()
	defer cbrInUseMu.Unlock()
	return cbrInUse[extractDir] > 0
}

// evictSoon runs EvictCBRCache in the background; a var so a test can wait for it.
var evictSoon = func() { evicting.Go(EvictCBRCache) }

// evicting is what evictSoon started. The settings change only once it is done.
var evicting sync.WaitGroup

// openExtractedCBR extracts a CBR archive to a cache directory and returns
// a reader that serves pages from disk. If already extracted, reuses the cache.
func openExtractedCBR(archivePath string) (*ExtractedCBRReader, error) {
	if cbrCacheDir == "" {
		// Fallback to in-memory if no cache dir configured
		return nil, fmt.Errorf("no CBR cache dir configured")
	}

	cacheKey := cbrCacheKey(archivePath)
	extractDir := filepath.Join(cbrCacheDir, cacheKey)
	markerFile := filepath.Join(extractDir, ".extracted")

	// A reader asks for several pages of a new comic at once. Two extractions
	// into one folder would spoil each other, so the later ones wait.
	defer lockExtraction(extractDir)()

	// The pages kept are this file's only as long as it is the same file: a
	// better scan can take its place under the same name.
	stamp := extractMarkerVersion
	if fi, err := os.Stat(archivePath); err == nil {
		stamp += fmt.Sprintf(" %d %d", fi.Size(), fi.ModTime().UnixNano())
	}

	if extractionCurrent(extractDir, stamp) {
		// Touch marker to update access time for LRU tracking
		now := time.Now()
		os.Chtimes(markerFile, now, now)
		if r, err := loadExtractedCBR(extractDir); err == nil && r.whole() {
			return r, nil
		} else if err == nil {
			r.Close()
		}
		log.Printf("unpacking %s again: pages of it were lost", filepath.Base(archivePath))
		os.RemoveAll(extractDir)
	}

	// Extract to disk
	if err := extractCBRToDisk(archivePath, extractDir, stamp); err != nil {
		// Clean up partial extraction
		os.RemoveAll(extractDir)
		return nil, fmt.Errorf("extracting cbr to disk: %w", err)
	}

	// Evict old entries if cache exceeds size limit
	evictSoon()

	return loadExtractedCBR(extractDir)
}

// cbrCacheKey generates a unique directory name from the archive path.
func cbrCacheKey(archivePath string) string {
	h := sha256.Sum256([]byte(archivePath))
	base := filepath.Base(archivePath)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	// Use first 12 hex chars of hash + sanitized name for readability
	return fmt.Sprintf("%x_%s", h[:6], sanitizeName(base))
}

func sanitizeName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, name)
	if len(name) > 60 {
		name = name[:60]
	}
	return name
}

// unnamedPage is the ending of an unpacked page whose name doesn't end as a
// picture's. What else is in the name can be anything.
const unnamedPage = ".page"

// extractCBRToDisk extracts all image pages and ComicInfo.xml from a CBR archive.
//
// It streams each entry straight from the archive to disk, one at a time, so peak
// memory is one page rather than the whole archive. (It used to go through the
// in-memory openCBR reader; a 370 MB trade paperback then needed ~1 GB of RSS and
// got the container OOM-killed at its 1 GiB cap, 2026-09-17.) Entries are written
// under temporary names first, then renamed to page_%04d in name order, which is
// what loadExtractedCBR expects.
func extractCBRToDisk(archivePath, extractDir, stamp string) error {
	// A crash can have left half of an earlier try.
	if err := os.RemoveAll(extractDir); err != nil {
		return err
	}
	if err := os.MkdirAll(extractDir, 0755); err != nil {
		return err
	}

	type rawPage struct {
		name, tmp string
		damaged   bool
		tooLarge  bool
	}
	var pages []rawPage
	n, damaged, cut, err := walkPages(archivePath, func(name string, info bool, write func(io.Writer) error) error {
		dst := filepath.Join(extractDir, "comicinfo.xml")
		switch {
		case info && isMetronInfo(name):
			dst = filepath.Join(extractDir, "metroninfo.xml")
		case !info:
			ext := strings.ToLower(filepath.Ext(name))
			if imageExts[ext] == "" {
				ext = unnamedPage
			}
			dst = filepath.Join(extractDir, fmt.Sprintf(".raw_%06d%s", len(pages), ext))
			pages = append(pages, rawPage{name: name, tmp: dst})
		}
		f, err := os.Create(dst)
		if err != nil {
			return err
		}
		bad := write(&pageLimit{w: f})
		if errors.Is(bad, ErrTooLarge) {
			log.Printf("unpacking %s: %s: %v", filepath.Base(archivePath), name, bad)
			if !info {
				pages[len(pages)-1].tooLarge = true
			}
		}
		start := make([]byte, 512)
		if bad != nil {
			n, _ := f.ReadAt(start, 0)
			start = start[:n]
		}
		if bad != nil && (info || !showsStill(start, bad)) {
			if err := f.Truncate(0); err != nil { // an empty page is a damaged one
				bad = err
			}
		}
		if err := f.Close(); err != nil && bad == nil {
			return err
		}
		return bad
	})
	if err != nil {
		return err
	}
	for i := range damaged {
		pages[i].damaged = true
	}
	for _, p := range pages[n:] {
		os.Remove(p.tmp)
	}
	pages = pages[:n]

	state := extractState{Cut: cut, Sizes: make([]int64, len(pages))}
	sort.SliceStable(pages, func(i, j int) bool { return PageLess(pages[i].name, pages[j].name) })
	for i, p := range pages {
		final := filepath.Join(extractDir, fmt.Sprintf("page_%04d%s", i, filepath.Ext(p.tmp)))
		if err := os.Rename(p.tmp, final); err != nil {
			return fmt.Errorf("naming page %d: %w", i, err)
		}
		fi, err := os.Stat(final)
		if err != nil {
			return err
		}
		state.Sizes[i] = fi.Size()
		if p.damaged {
			state.Damaged = append(state.Damaged, i)
		}
		if p.tooLarge {
			state.TooLarge = append(state.TooLarge, i)
		}
	}
	if isPack(archivePath) {
		for _, p := range pages {
			state.Names = append(state.Names, p.name)
		}
	}
	if b, err := json.Marshal(state); err != nil {
		return err
	} else if err := os.WriteFile(filepath.Join(extractDir, ".state"), b, 0644); err != nil {
		return err
	}

	// Write marker file to signal extraction is complete
	marker := filepath.Join(extractDir, ".extracted")
	if err := os.WriteFile(marker, []byte(stamp), 0644); err != nil {
		return err
	}

	return nil
}

// loadExtractedCBR loads an already-extracted CBR from a cache directory.
func loadExtractedCBR(extractDir string) (*ExtractedCBRReader, error) {
	entries, err := os.ReadDir(extractDir)
	if err != nil {
		return nil, fmt.Errorf("reading extract dir: %w", err)
	}

	var info details
	r := &ExtractedCBRReader{cacheDir: extractDir, close: useExtraction(extractDir)}
	if b, err := os.ReadFile(filepath.Join(extractDir, ".state")); err == nil {
		json.Unmarshal(b, &r.state)
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		lower := strings.ToLower(name)

		if isDetails(lower) {
			data, err := os.ReadFile(filepath.Join(extractDir, name))
			if err == nil {
				info.set(lower, data)
			}
			continue
		}

		if strings.HasPrefix(lower, "page_") {
			r.pages = append(r.pages, extractedPage{
				path: filepath.Join(extractDir, name),
				name: name,
			})
		}
	}

	r.comicXML = info.xml()
	sort.Slice(r.pages, func(i, j int) bool {
		return PageLess(r.pages[i].name, r.pages[j].name)
	})
	if len(r.state.Names) == len(r.pages) {
		for i, name := range r.state.Names {
			r.pages[i].name = name
		}
	}

	return r, nil
}

// whole reports whether every page is still as large as when it was unpacked. A
// power cut can leave pages empty that seemed written, and someone clearing up
// can take some away.
func (r *ExtractedCBRReader) whole() bool {
	if r.state.Sizes == nil {
		return true
	}
	if len(r.pages) != len(r.state.Sizes) {
		return false
	}
	for i, p := range r.pages {
		if fi, err := os.Stat(p.path); err != nil || fi.Size() != r.state.Sizes[i] {
			return false
		}
	}
	return true
}

// Incomplete and DamagedPages are as those of CBRReader.
func (r *ExtractedCBRReader) Incomplete() bool    { return r.state.Cut }
func (r *ExtractedCBRReader) DamagedPages() []int { return r.state.Damaged }

func (r *ExtractedCBRReader) PageCount() int { return len(r.pages) }

func (r *ExtractedCBRReader) PageNames() []string {
	out := make([]string, len(r.pages))
	for i, p := range r.pages {
		out[i] = p.name
	}
	return out
}

func (r *ExtractedCBRReader) PageAt(index int) (io.ReadCloser, string, error) {
	if index < 0 || index >= len(r.pages) {
		return nil, "", fmt.Errorf("page index %d out of range (0-%d)", index, len(r.pages)-1)
	}
	page := r.pages[index]
	ext := strings.ToLower(filepath.Ext(page.name))
	data, err := os.ReadFile(page.path)
	if err != nil {
		return nil, "", fmt.Errorf("opening page %d: %w", index, err)
	}
	if slices.Contains(r.state.TooLarge, index) {
		return nil, "", fmt.Errorf("reading page %d: %w", index, ErrTooLarge)
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("page %d: %w", index, errDamagedPage)
	}
	rc, contentType := servePage(data, imageExts[ext])
	return rc, contentType, nil
}

func (r *ExtractedCBRReader) ComicInfoXML() []byte { return r.comicXML }
func (r *ExtractedCBRReader) Close() error         { r.close(); return nil }

// cacheEntry tracks a cached extraction for LRU eviction.
type cacheEntry struct {
	path       string
	size       int64
	accessTime time.Time
}

// StartCBRCacheEvictor runs eviction once immediately, then on every tick of interval.
// Safe to call with interval=0 to skip the periodic loop and only run startup eviction.
func StartCBRCacheEvictor(interval time.Duration) {
	go tidyCBRCache()
	if interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			tidyCBRCache()
		}
	}()
}

func tidyCBRCache() {
	removeLeftovers(24 * time.Hour)
	EvictCBRCache()
}

// EvictCBRCache removes least-recently-used cache entries until total size is
// under the limit. A comic that is open stays, even when it is over it alone.
func EvictCBRCache() {
	if limit := cbrCacheMaxBytes.Load(); limit > 0 {
		evictTo(limit)
	}
}

// ClearPageCache removes every unpacked comic and drawn PDF that isn't open. They
// are made again when someone reads them.
func ClearPageCache() {
	removeLeftovers(time.Hour)
	evictTo(0)
}

// PageCacheSize is how many bytes unpacked comics and drawn PDFs take. What the
// PDF and picture engines keep beside them isn't counted: it never grows.
func PageCacheSize() (total int64) {
	if cbrCacheDir == "" {
		return 0
	}
	entries, _ := os.ReadDir(cbrCacheDir) // none yet
	for _, e := range entries {
		if e.IsDir() && pageFolder.MatchString(e.Name()) {
			total += dirSize(filepath.Join(cbrCacheDir, e.Name()))
		}
	}
	return total
}

func evictTo(limit int64) {
	if cbrCacheDir == "" {
		return
	}
	entries, err := os.ReadDir(cbrCacheDir)
	if err != nil {
		return
	}

	var cacheEntries []cacheEntry
	var totalSize int64

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirPath := filepath.Join(cbrCacheDir, e.Name())
		markerPath := filepath.Join(dirPath, ".extracted")
		markerInfo, err := os.Stat(markerPath)
		if err != nil {
			if unlock, ok := tryLockExtraction(dirPath); ok { // else it is being filled
				if abandoned(dirPath) {
					os.RemoveAll(dirPath)
				}
				unlock()
			}
			continue
		}

		dirSize := dirSize(dirPath)
		totalSize += dirSize
		cacheEntries = append(cacheEntries, cacheEntry{
			path:       dirPath,
			size:       dirSize,
			accessTime: markerInfo.ModTime(),
		})
	}

	if totalSize <= limit {
		return
	}

	// Sort oldest-accessed first
	sort.Slice(cacheEntries, func(i, j int) bool {
		return cacheEntries[i].accessTime.Before(cacheEntries[j].accessTime)
	})

	for _, entry := range cacheEntries {
		if totalSize <= limit {
			break
		}
		unlock := lockExtraction(entry.path)
		if fi, err := os.Stat(filepath.Join(entry.path, ".extracted")); err == nil && fi.ModTime().After(entry.accessTime) {
			unlock()
			continue // opened since we looked
		}
		if extractionInUse(entry.path) {
			unlock()
			continue
		}
		log.Printf("cbr cache evicting %s (last accessed %s, %d MB)",
			filepath.Base(entry.path), entry.accessTime.Format("2006-01-02"), entry.size/(1024*1024))
		err := os.RemoveAll(entry.path)
		unlock()
		if err != nil {
			log.Printf("cbr cache eviction failed for %s: %v", entry.path, err)
			continue
		}
		totalSize -= entry.size
	}
}

// pageFolder is what the folders of unpacked comics and drawn PDFs are called.
// The PDF and AVIF engines keep folders of their own beside them.
var pageFolder = regexp.MustCompile(`^(pdf_)?[0-9a-f]{12,16}_`)

// removeLeftovers removes what a crash left half unpacked. Without a finish mark
// nobody can use it, and it counts for no limit. Unpacking adds to its folder
// all the time, so one that is as old as age isn't being filled.
func removeLeftovers(age time.Duration) {
	if cbrCacheDir == "" {
		return
	}
	entries, _ := os.ReadDir(cbrCacheDir) // none yet
	left := func(dir string) bool {
		if _, err := os.Stat(filepath.Join(dir, ".extracted")); !os.IsNotExist(err) {
			return false
		}
		fi, err := os.Stat(dir)
		return err == nil && time.Since(fi.ModTime()) > age
	}
	for _, e := range entries {
		dir := filepath.Join(cbrCacheDir, e.Name())
		if !e.IsDir() || !pageFolder.MatchString(e.Name()) || !left(dir) {
			continue
		}
		unlock := lockExtraction(dir)
		if left(dir) { // still, now that nobody is at it
			size := dirSize(dir)
			if err := os.RemoveAll(dir); err != nil {
				log.Printf("cbr cache: removing the half unpacked %s: %v", e.Name(), err)
			} else {
				log.Printf("cbr cache: removed the half unpacked %s, %d MB", e.Name(), size>>20)
			}
		}
		unlock()
	}
}

// dirSize returns the total size of all files in a directory (non-recursive).
func dirSize(path string) int64 {
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// extractMarkerVersion starts the .extracted marker's content; the size and time
// of the file follow. Bump it when the
// extracted layout or page order changes so old extractions are redone.
const extractMarkerVersion = "v9-metroninfo"

// extractionCurrent reports whether extractDir holds a finished extraction with
// this stamp. Any other is removed so it can be redone cleanly.
func extractionCurrent(extractDir, stamp string) bool {
	b, err := os.ReadFile(filepath.Join(extractDir, ".extracted"))
	if err != nil {
		return false
	}
	if string(b) != stamp {
		os.RemoveAll(extractDir)
		return false
	}
	return true
}

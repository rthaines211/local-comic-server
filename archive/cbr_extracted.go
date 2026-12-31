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
	"sort"
	"strings"
	"sync"
	"time"
)

// ExtractedCBRReader serves CBR pages from a pre-extracted cache directory.
// On first access, pages are extracted to disk. Subsequent opens reuse the cache.
type ExtractedCBRReader struct {
	pages    []extractedPage
	comicXML []byte
	cacheDir string
	close    func()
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
var cbrCacheMaxBytes int64

// SetCBRCacheDir sets the directory used for CBR page extraction cache.
func SetCBRCacheDir(dir string) {
	cbrCacheDir = dir
}

// SetCBRCacheMaxGB sets the maximum cache size in gigabytes.
func SetCBRCacheMaxGB(gb float64) {
	cbrCacheMaxBytes = int64(gb * 1024 * 1024 * 1024)
}

var cbrExtracting sync.Map // extraction folder -> *sync.Mutex

// lockExtraction keeps others from filling, reading in or clearing an
// extraction folder until the function it returns is called.
func lockExtraction(extractDir string) (unlock func()) {
	mu, _ := cbrExtracting.LoadOrStore(extractDir, new(sync.Mutex))
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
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
var evictSoon = func() { go EvictCBRCache() }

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
		return loadExtractedCBR(extractDir)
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

// extractCBRToDisk extracts all image pages and ComicInfo.xml from a CBR archive.
//
// It streams each entry straight from the archive to disk, one at a time, so peak
// memory is one page rather than the whole archive. (It used to go through the
// in-memory openCBR reader; a 370 MB trade paperback then needed ~1 GB of RSS and
// got the container OOM-killed at its 1 GiB cap, 2026-09-17.) Entries are written
// under temporary names first, then renamed to page_%04d in name order, which is
// what loadExtractedCBR expects.
//
// A pack of comics also gets a list of its pages' names, for the chapters.
func extractCBRToDisk(archivePath, extractDir, stamp string) error {
	n, err := extractPages(archivePath, extractDir, isImageName)
	if err != nil {
		return err
	}
	if n == 0 {
		if names, err := pagesByContent(archivePath); err == nil && len(names) > 0 {
			if _, err := extractPages(archivePath, extractDir, func(name string) bool { return names[name] }); err != nil {
				return err
			}
		}
	}
	// Write marker file to signal extraction is complete
	return os.WriteFile(filepath.Join(extractDir, ".extracted"), []byte(stamp), 0644)
}

const (
	packNames    = "names.json"
	tooLargePage = ".toolarge" // the ending of an empty file in the place of such a page
)

func extractPages(archivePath, extractDir string, isPage func(name string) bool) (int, error) {
	if err := os.MkdirAll(extractDir, 0755); err != nil {
		return 0, err
	}

	type rawPage struct{ name, tmp string }
	var pages []rawPage
	err := walkCBR(archivePath, func(name string, write func(io.Writer) error) error {
		if isMacJunk(name) {
			return nil
		}
		var dst string
		switch {
		case strings.EqualFold(filepath.Base(name), "ComicInfo.xml"):
			dst = filepath.Join(extractDir, "comicinfo.xml")
		case isPage(name):
			ext := strings.ToLower(filepath.Ext(name))
			if imageExts[ext] == "" {
				ext = ".page" // what else is in the name can be anything
			}
			dst = filepath.Join(extractDir, fmt.Sprintf(".raw_%06d%s", len(pages), ext))
			pages = append(pages, rawPage{name: name, tmp: dst})
		default:
			return nil
		}
		f, err := os.Create(dst)
		if err != nil {
			return err
		}
		err = write(&pageLimit{w: f})
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if errors.Is(err, ErrTooLarge) {
			log.Printf("unpacking %s: %s: %v", filepath.Base(archivePath), name, err)
			os.Remove(dst)
			if filepath.Base(dst) == "comicinfo.xml" {
				return nil
			}
			dst += tooLargePage // the others are fine, and keep their numbers
			pages[len(pages)-1].tmp = dst
			err = os.WriteFile(dst, nil, 0o644)
		}
		if err != nil {
			return fmt.Errorf("extracting %s: %w", name, err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}

	sort.Slice(pages, func(i, j int) bool { return PageLess(pages[i].name, pages[j].name) })
	names := make([]string, len(pages))
	for i, p := range pages {
		names[i] = p.name
		final := filepath.Join(extractDir, fmt.Sprintf("page_%04d%s", i, filepath.Ext(p.tmp)))
		if err := os.Rename(p.tmp, final); err != nil {
			return 0, fmt.Errorf("naming page %d: %w", i, err)
		}
	}
	if isPack(archivePath) {
		data, err := json.Marshal(names)
		if err == nil {
			err = os.WriteFile(filepath.Join(extractDir, packNames), data, 0o644)
		}
		if err != nil {
			return 0, err
		}
	}
	return len(pages), nil
}

// loadExtractedCBR loads an already-extracted CBR from a cache directory.
func loadExtractedCBR(extractDir string) (*ExtractedCBRReader, error) {
	entries, err := os.ReadDir(extractDir)
	if err != nil {
		return nil, fmt.Errorf("reading extract dir: %w", err)
	}

	r := &ExtractedCBRReader{cacheDir: extractDir, close: useExtraction(extractDir)}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		lower := strings.ToLower(name)

		if lower == "comicinfo.xml" {
			data, err := os.ReadFile(filepath.Join(extractDir, name))
			if err == nil {
				r.comicXML = data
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

	sort.Slice(r.pages, func(i, j int) bool {
		return PageLess(r.pages[i].name, r.pages[j].name)
	})
	if data, err := os.ReadFile(filepath.Join(extractDir, packNames)); err == nil {
		var names []string
		if json.Unmarshal(data, &names) == nil && len(names) == len(r.pages) {
			for i := range names {
				r.pages[i].name = names[i]
			}
		}
	}

	return r, nil
}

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
	if filepath.Ext(page.path) == tooLargePage {
		return nil, "", fmt.Errorf("reading page %d: %w", index, ErrTooLarge)
	}
	data, err := os.ReadFile(page.path)
	if err != nil {
		return nil, "", fmt.Errorf("opening page %d: %w", index, err)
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
	go EvictCBRCache()
	if interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			EvictCBRCache()
		}
	}()
}

// EvictCBRCache removes least-recently-used cache entries until total size is
// under the limit. A comic that is open stays, even when it is over it alone.
func EvictCBRCache() {
	if cbrCacheMaxBytes <= 0 || cbrCacheDir == "" {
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
			continue // not a valid cache entry
		}

		dirSize := dirSize(dirPath)
		totalSize += dirSize
		cacheEntries = append(cacheEntries, cacheEntry{
			path:       dirPath,
			size:       dirSize,
			accessTime: markerInfo.ModTime(),
		})
	}

	if totalSize <= cbrCacheMaxBytes {
		return
	}

	// Sort oldest-accessed first
	sort.Slice(cacheEntries, func(i, j int) bool {
		return cacheEntries[i].accessTime.Before(cacheEntries[j].accessTime)
	})

	for _, entry := range cacheEntries {
		if totalSize <= cbrCacheMaxBytes {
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
const extractMarkerVersion = "v7-more-pages"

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

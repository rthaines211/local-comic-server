package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// cachedArchive holds an open archive reader with an expiry.
type cachedArchive struct {
	path    string
	stamp   string         // fileStamp when it was opened
	reader  archive.Reader // replaced under mu when a page can't be read
	expires time.Time
	mu      sync.Mutex // per-archive lock for page reads
}

var (
	archiveMu    sync.Mutex
	archiveCache = make(map[string]*cachedArchive)
)

// pageAt reads a page. When that fails the comic is opened again and the page
// tried once more: an open file stays broken after its drive went away and came
// back, and a CBR's unpacked pages can be cleared from the cache. A PDF's reader
// opens the file for every page, so it needs neither that nor the lock, and a
// page it has already drawn shouldn't wait for one it is drawing.
func (c *cachedArchive) pageAt(i int) (io.ReadCloser, string, error) {
	if archive.IsPDF(c.path) {
		return c.reader.PageAt(i)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rc, contentType, err := c.reader.PageAt(i)
	if err == nil || i < 0 || i >= c.reader.PageCount() {
		return rc, contentType, err
	}
	fresh, openErr := archive.Open(c.path)
	if openErr != nil {
		return nil, "", err // still away; the next page tries again
	}
	c.reader.Close()
	c.reader = fresh
	return c.reader.PageAt(i)
}

// close waits for a page being read.
func (c *cachedArchive) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reader.Close()
}

// fileStamp tells one file from another that took its name, or "" when it can't
// be asked.
func fileStamp(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

// getArchive returns a cached or freshly opened archive reader.
func getArchive(absPath string) (*cachedArchive, error) {
	stamp := fileStamp(absPath)
	archiveMu.Lock()

	// Clean expired entries
	now := time.Now()
	for k, v := range archiveCache {
		if now.After(v.expires) {
			go v.close()
			delete(archiveCache, k)
		}
	}

	if cached, ok := archiveCache[absPath]; ok && stamp != "" && cached.stamp != stamp {
		go cached.close() // another comic has its name now, or its details were written
		delete(archiveCache, absPath)
	} else if ok {
		cached.expires = now.Add(20 * time.Minute)
		archiveMu.Unlock()
		return cached, nil
	}

	// Release global lock before slow I/O
	archiveMu.Unlock()

	ar, err := archive.Open(absPath)
	if err != nil {
		return nil, err
	}

	entry := &cachedArchive{
		path:    absPath,
		stamp:   stamp,
		reader:  ar,
		expires: now.Add(20 * time.Minute),
	}

	archiveMu.Lock()
	// Check if another goroutine raced us
	if existing, ok := archiveCache[absPath]; ok {
		if existing.stamp == stamp {
			archiveMu.Unlock()
			ar.Close()
			return existing, nil
		}
		go existing.close()
	}
	archiveCache[absPath] = entry
	archiveMu.Unlock()

	return entry, nil
}

// staysInside reports whether a path from a request, already cleaned, stays in
// the folder it is joined to. Two dots in a name ("What If... 001.cbz") are
// fine; only a ".." of its own climbs out.
func staysInside(cleaned string) bool {
	return filepath.IsAbs(cleaned) || filepath.IsLocal(cleaned)
}

func (s *Server) resolveComicPath(id string) (string, error) {
	relPath, err := idToPath(id)
	if err != nil {
		return "", fmt.Errorf("invalid comic id: %w", err)
	}
	cleaned := filepath.Clean(relPath)
	if !staysInside(cleaned) {
		return "", fmt.Errorf("invalid path")
	}
	var found []string
	for _, root := range s.ComicDirs {
		if store.RootOffline(root) {
			continue // a stat on a dead mount can hang
		}
		abs := filepath.Join(root, cleaned)
		absResolved, err := filepath.Abs(abs)
		if err != nil || !strings.HasPrefix(absResolved, root) {
			continue
		}
		if _, err := os.Stat(abs); err == nil {
			found = append(found, abs)
		}
	}
	if len(found) == 0 {
		return "", fmt.Errorf("comic not found")
	}
	if len(found) > 1 {
		if listed := s.listedPath(id, filepath.Base(cleaned)); slices.Contains(found, listed) {
			return listed, nil
		}
	}
	return found[0], nil
}

// listedPath is where the file of a listed comic is: in the library folder its
// series was found in. Another can hold a folder and file of the same names,
// which the library doesn't show.
func (s *Server) listedPath(id, filename string) string {
	if s.Store == nil {
		return ""
	}
	seriesID, err := s.Store.SeriesIDForComic(id)
	if err != nil {
		return ""
	}
	series, err := s.Store.GetSeries(seriesID)
	if err != nil {
		return ""
	}
	return filepath.Join(store.IssueDir(series.FolderPath, id, filename), filename)
}

// seriesFolder is a series' folder on disk, or "" when it isn't there or no
// longer in a library folder. Never look it up by name: another library folder
// can hold one of the same name.
func (s *Server) seriesFolder(series *store.Series) string {
	for _, root := range s.ComicDirs {
		if rel, err := filepath.Rel(root, series.FolderPath); err != nil || !filepath.IsLocal(rel) {
			continue
		}
		if _, err := os.Stat(series.FolderPath); err == nil {
			return series.FolderPath
		}
	}
	return ""
}

// readComicInfo resolves the comic by id, opens (or reuses cached) the archive,
// parses ComicInfo.xml, and returns the resolved metadata.ComicInfo. The result
// is also cached, for as long as it is the same file, so subsequent calls are cheap. Errors are
// returned without HTTP context so callers can decide how to handle them.
func (s *Server) readComicInfo(id string) (*metadata.ComicInfo, error) {
	absPath, err := s.resolveComicPath(id)
	if err != nil {
		return nil, err
	}
	cacheKey := "info:" + id + ":" + fileStamp(absPath)
	if cached, ok := s.Cache.Get(cacheKey); ok {
		if info, ok := cached.(*metadata.ComicInfo); ok {
			return info, nil
		}
	}
	cached, err := getArchive(absPath)
	if err != nil {
		return nil, err
	}
	cached.mu.Lock()
	info, err := metadata.ParseComicInfo(cached.reader.ComicInfoXML())
	pageCount := cached.reader.PageCount()
	epub, _ := cached.reader.(*archive.EPUBReader)
	cached.mu.Unlock()
	if err != nil {
		// Its details can't be read, but the comic can: a reader needs only the
		// page count to open it.
		log.Printf("comic info: %s: %v", filepath.Base(absPath), err)
		info = &metadata.ComicInfo{}
	}
	// Never the details' own count: a reader shows this many pages, and a wrong
	// one would hide the last ones or add empty ones.
	info.PageCount = pageCount
	if epub != nil && epub.RightToLeft {
		info.ReadingDirection = "rtl"
	}
	s.Cache.Set(cacheKey, info)
	return info, nil
}

func (s *Server) HandleComicInfo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Preserve the prior behavior: path resolution failures → 404, anything else → 500.
	if _, err := s.resolveComicPath(id); err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	info, err := s.readComicInfo(id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

func (s *Server) HandleComicPage(w http.ResponseWriter, r *http.Request) {
	s.notePageServed() // let the tagger worker yield while the user is reading
	id := r.PathValue("id")
	s.noteComicServed(id)
	numStr := r.PathValue("num")
	absPath, err := s.resolveComicPath(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	pageNum, err := strconv.Atoi(numStr)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid page number")
		return
	}
	cached, err := getArchive(absPath)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	rc, contentType, err := cached.pageAt(pageNum)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to read page")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if _, err := w.Write(data); err != nil {
		log.Printf("write error serving page %d of %s: %v", pageNum, id, err)
	}
}

func (s *Server) HandleDownloadComic(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.noteComicServed(id)
	absPath, err := s.resolveComicPath(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}

	info, err := os.Stat(absPath)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "file not found")
		return
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	contentType := "application/octet-stream"
	switch ext {
	case ".cbz":
		contentType = "application/x-cbz"
	case ".cbr":
		contentType = "application/x-cbr"
	case ".cb7":
		contentType = "application/x-cb7"
	case ".pdf":
		contentType = "application/pdf"
	case ".epub":
		contentType = "application/epub+zip"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(absPath)))

	http.ServeFile(w, r, absPath)
}

// thumbGo saves a cover's thumbnail in the background; tests run it in line,
// so that nothing writes to their folder once they are done.
var thumbGo = func(f func()) { go f() }

func (s *Server) HandleComicCover(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	// Check for cached thumbnail
	if s.CoverDir != "" {
		thumbPath := filepath.Join(s.CoverDir, "comic_"+id+".jpg")
		if _, err := os.Stat(thumbPath); err == nil {
			w.Header().Set("Cache-Control", "public, max-age=86400")
			http.ServeFile(w, r, thumbPath)
			return
		}
	}

	absPath, err := s.resolveComicPath(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	cached, err := getArchive(absPath)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	rc, contentType, err := cached.pageAt(0)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	defer rc.Close()

	// Lazily generate and cache thumbnail in background
	if s.CoverDir != "" {
		thumbPath := filepath.Join(s.CoverDir, "comic_"+id+".jpg")
		thumbGo(func() {
			ar, err := getArchive(absPath)
			if err != nil {
				return
			}
			pageRC, _, err := ar.pageAt(0)
			if err != nil {
				return
			}
			defer pageRC.Close()
			GenerateThumbnail(pageRC, thumbPath)
		})
	}

	data, err := io.ReadAll(rc)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to read cover")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if _, err := w.Write(data); err != nil {
		log.Printf("write error serving cover for %s: %v", id, err)
	}
}

func (s *Server) HandleRenameComic(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	// Decode the comic path from base64 ID
	relPath, err := idToPath(id)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid comic id")
		return
	}

	// Parse request body
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	// Validate new name
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "name is required")
		return
	}
	if strings.ContainsAny(req.Name, "/\\") {
		writeJSONError(w, http.StatusBadRequest, "name must not contain path separators")
		return
	}

	// A file in a downloader's twin folder keeps its name: Mylar tracks it
	// by path and would re-download it.
	if s.isTwinFolderComic(id, filepath.Base(relPath)) {
		writeJSONError(w, http.StatusConflict, "comic is in a downloader's twin folder; merge the folders first")
		return
	}

	// Another root can hold a file with this id; it would be renamed in the
	// offline one's place.
	if seriesID, err := s.Store.SeriesIDForComic(id); err == nil {
		if series, err := s.Store.GetSeries(seriesID); err == nil && store.FolderOffline(series.FolderPath) {
			writeJSONError(w, http.StatusConflict, store.OfflineRefusal)
			return
		}
	}

	// Resolve absolute path on disk
	absPath, err := s.resolveComicPath(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "comic not found")
		return
	}

	// Build new path: same directory, new name, same extension
	dir := filepath.Dir(absPath)
	ext := filepath.Ext(absPath)
	newAbsPath := filepath.Join(dir, req.Name+ext)

	// Check if target already exists
	if _, err := os.Stat(newAbsPath); err == nil {
		writeJSONError(w, http.StatusConflict, "a file with that name already exists")
		return
	}

	// Rename on disk
	if err := os.Rename(absPath, newAbsPath); err != nil {
		log.Printf("rename failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "rename failed")
		return
	}

	// Compute new relative path and ID
	newRelPath := filepath.Join(filepath.Dir(relPath), req.Name+ext)
	newID := pathToID(newRelPath)

	if err := s.Store.MigrateComicIDFull(id, newID, req.Name+ext); err != nil {
		log.Printf("rename migrate %s: %v", id, err)
		if rerr := os.Rename(newAbsPath, absPath); rerr != nil {
			log.Printf("rename rollback failed: %v", rerr)
		}
		writeJSONError(w, http.StatusInternalServerError, "rename failed")
		return
	}

	// Invalidate thumbnail cache for old ID
	if s.CoverDir != "" {
		thumbPath := filepath.Join(s.CoverDir, "comic_"+id+".jpg")
		os.Remove(thumbPath)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"id":   newID,
		"name": req.Name + ext,
	})
}

// isTwinFolderComic reports whether comic id lives in a twin folder of its
// series (store.InTwinFolder). An id with no issue row is not.
func (s *Server) isTwinFolderComic(id, filename string) bool {
	if s.Store == nil {
		return false
	}
	seriesID, err := s.Store.SeriesIDForComic(id)
	if err != nil {
		return false
	}
	series, err := s.Store.GetSeries(seriesID)
	return err == nil && store.InTwinFolder(series.FolderPath, id, filename)
}

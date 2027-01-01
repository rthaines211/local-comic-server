package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/rename"
	"github.com/rthaines211/gutter-server/store"
	"github.com/rthaines211/gutter-server/writeback"
)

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
	if !s.canBeComic(id, cleaned) {
		return "", fmt.Errorf("comic not found")
	}
	var places []string
	for _, root := range s.comicDirs() {
		if store.RootOffline(root) {
			continue // a stat on a dead mount can hang
		}
		abs := filepath.Join(root, cleaned)
		absResolved, err := filepath.Abs(abs)
		if err != nil || !strings.HasPrefix(absResolved, root) {
			continue
		}
		places = append(places, abs)
	}
	// Where it is listed first: another folder can hold one of the same name,
	// and its drive may not answer.
	listed := s.listedPath(id, filepath.Base(cleaned))
	if i := slices.Index(places, listed); i > 0 {
		places = slices.Insert(slices.Delete(places, i, i+1), 0, listed)
	}
	stuck := false
	for _, abs := range places {
		if s.driveStuck(abs) {
			if abs == listed {
				return "", errDriveStuck
			}
			stuck = true
			continue
		}
		if fi, err := os.Stat(abs); err == nil && !fi.IsDir() {
			return abs, nil
		}
	}
	if stuck {
		return "", errDriveStuck
	}
	return "", fmt.Errorf("comic not found")
}

// canBeComic keeps everything else in a comics folder from being asked for as a
// comic: an id is only a path that anyone can make.
func (s *Server) canBeComic(id, path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return comicExts[ext] || packedExts[ext] && s.Store != nil && s.Store.ComicExists(id)
}

// listedPath is where the file of a listed comic is: in the library folder the
// scan found it in. Another can hold a folder and file of the same names,
// which the library doesn't show.
func (s *Server) listedPath(id, filename string) string {
	if s.Store == nil {
		return ""
	}
	dir, _, err := s.Store.ComicDir(id)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, filename)
}

// seriesFolder is a series' folder on disk, or "" when it isn't there or no
// longer in a library folder. Never look it up by name: another library folder
// can hold one of the same name.
func (s *Server) seriesFolder(series *store.Series) string {
	for _, root := range s.comicDirs() {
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
	absPath, isCopy, err := s.comicToRead(id)
	if err != nil {
		return nil, err
	}
	cacheKey := "info:" + id + ":" + fileStamp(absPath)
	if cached, ok := s.Cache.Get(cacheKey); ok {
		if info, ok := cached.(*metadata.ComicInfo); ok {
			return info, nil
		}
	}
	stamp := statStamp(absPath)
	cached, err := getArchive(absPath)
	if err != nil {
		return nil, err
	}
	defer cached.release()
	cached.mu.RLock()
	info, err := metadata.ParseComicInfo(cached.reader.ComicInfoXML())
	pageCount, pageNames := cached.reader.PageCount(), cached.reader.PageNames()
	epub, _ := cached.reader.(*archive.EPUBReader)
	incomplete, damaged := archive.Flaws(cached.reader)
	var outline []metadata.OutlineItem
	if info == nil || len(info.Chapters) == 0 {
		outline = archive.Outline(cached.reader)
	}
	cached.mu.RUnlock()
	if err != nil {
		// Its details can't be read, but the comic can: a reader needs only the
		// page count to open it.
		log.Printf("comic info: %s: %v", filepath.Base(absPath), err)
		info = &metadata.ComicInfo{}
	}
	ownPages(absPath, info)
	if len(info.Chapters) == 0 {
		info.Chapters = metadata.OutlineChapters(outline, pageCount)
	}
	if len(info.Chapters) == 0 && epub == nil { // folders in an ePUB are how it's packed
		info.Chapters = metadata.FolderChapters(pageNames)
		if len(info.Chapters) == 0 {
			info.Chapters = metadata.PageNameChapters(pageNames)
		}
	}
	// Never the details' own count: a reader shows this many pages, and a wrong
	// one would hide the last ones or add empty ones.
	info.PageCount = pageCount
	info.Incomplete, info.DamagedPages = incomplete, damaged
	if s.Store != nil && !isCopy { // a copy is of a file that was looked at
		notePages(s.Store, id, absPath, stamp, incomplete) // the scan may not have seen this file yet
		if !incomplete && pageCount > 0 {
			if err := s.Store.FitPlace(id, pageCount); err != nil {
				log.Printf("comic info: reading place in %s: %v", filepath.Base(absPath), err)
			}
		}
		s.noticeSwap(id, absPath, stamp)
	}
	if info.RightToLeft || epub != nil && epub.RightToLeft {
		info.ReadingDirection = "rtl"
	}
	s.Cache.Set(cacheKey, info)
	return info, nil
}

// plainPeople is info with its people's names as they are sent (store.PlainNames).
func plainPeople(info *metadata.ComicInfo) *metadata.ComicInfo {
	out := *info
	for _, names := range []*string{&out.Writer, &out.Penciller, &out.Inker, &out.Colorist, &out.Letterer, &out.CoverArtist, &out.Editor} {
		*names = store.PlainNames(*names)
	}
	return &out
}

func (s *Server) HandleComicInfo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Preserve the prior behavior: path resolution failures → 404, anything else → 500.
	path, _, err := s.comicToRead(id)
	if err != nil {
		s.writeNotFound(w, id, err)
		return
	}
	info, err := s.readComicInfo(id)
	if err != nil {
		s.writeNotOpened(w, path, err)
		return
	}
	info = plainPeople(info)
	if s.Store != nil {
		// What someone chose for the series goes over what the comic says. SpinRack
		// has asked for this since 1.2, so an iPad needs nothing new.
		if d, err := s.Store.DirectionFor(id); err != nil {
			log.Printf("comic info: direction of %s: %v", filepath.Base(path), err)
		} else if d == "rtl" {
			info.ReadingDirection = d
		} else if d != "" {
			info.ReadingDirection = ""
		}
		if typed, err := s.Store.TypedPeople(id); err == nil && len(typed) > 0 {
			writeback.TypeInto(info, typed)
		}
	}
	out := struct {
		*metadata.ComicInfo
		Error string `json:"error,omitempty"`
		Code  string `json:"code,omitempty"`
	}{ComicInfo: info}
	if info.PageCount == 0 { // not an error status: there are details to show
		out.Code = noPages(path)
		out.Error = problemText(out.Code, path)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) HandleComicPage(w http.ResponseWriter, r *http.Request) {
	s.notePageServed() // let the tagger worker yield while the user is reading
	if ip := net.ParseIP(clientAddr(r)); ip == nil || !ip.IsLoopback() {
		s.lastPageAway.Store(s.lastPageServed.Load())
	}
	read := readsPage()
	defer read()
	id := r.PathValue("id")
	s.noteComicServed(id)
	numStr := r.PathValue("num")
	absPath, isCopy, err := s.comicToRead(id)
	if err != nil {
		s.writeNotFound(w, id, err)
		return
	}
	pageNum, err := strconv.Atoi(numStr)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid page number")
		return
	}
	cached, err := getArchive(absPath)
	if err != nil {
		s.writeNotOpened(w, absPath, err)
		return
	}
	defer cached.release()
	width := widthAsked(r)
	is := []string{pagesHow, id, numStr, cached.stamp}
	if width > 0 {
		is = append(is, strconv.Itoa(width))
	}
	// Only a PDF's pages can be had sharper: they are drawn, not kept as pictures.
	cached.mu.RLock()
	pdf, _ := cached.reader.(*archive.PDFReader)
	cached.mu.RUnlock()
	sharp := pdf != nil && r.URL.Query().Get("zoom") == strconv.Itoa(archive.PDFZoom)
	if sharp {
		is = append(is, "sharp")
	}
	if keepFor(w, r, is...) {
		return
	}
	var data []byte
	var contentType string
	switch {
	case sharp:
		data, contentType, err = wholePage(pdf.SharpPageAt(pageNum))
	case pdf != nil: // has its own way to draw ahead
		data, contentType, err = wholePage(cached.pageAt(pageNum))
	default:
		data, contentType, err = cached.page(r.Context(), pageNum)
	}
	if err != nil {
		w.Header().Del("ETag") // only the page is to be kept
		w.Header().Del("Cache-Control")
		s.writeNoPage(w, cached, pageNum, err)
		return
	}
	// LCS asks for the page a comic would open on before anyone opens it. That
	// is not reading yet, so nothing more is got ready.
	ahead := r.Header.Get("Sec-Purpose") == "prefetch"
	if !isCopy && !ahead {
		s.Reading.want(id, cached)
	}
	if pdf != nil && !ahead {
		pdf.DrawAhead(pageNum)
	}
	read()
	if pdf == nil && !ahead {
		cached.readAhead()
	}
	if width > 0 {
		if small := smallerPage(r.Context(), data, width); small != nil {
			data, contentType = small, "image/jpeg"
		}
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if _, err := w.Write(data); err != nil {
		log.Printf("a page wasn't sent to its end: %v", err) // not which: it may be read privately
	}
}

// wholePage reads what PageAt gives to its end.
func wholePage(rc io.ReadCloser, contentType string, err error) ([]byte, string, error) {
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	return data, contentType, err
}

// saveAs is the Content-Disposition for a file of this name. filename* gives any
// name whole (RFC 6266). filename comes first, with its letters as they are, for
// apps that know only that one: KOReader saves the comic under what is between
// the quotes, so there can be none inside.
func saveAs(name string) string {
	plain := strings.Map(func(r rune) rune {
		switch {
		case r == '"':
			return '\''
		case r == '\\' || r == utf8.RuneError || unicode.IsControl(r):
			return '_'
		}
		return r
	}, name)
	var full strings.Builder
	for _, b := range []byte(strings.ToValidUTF8(name, "_")) {
		if b < utf8.RuneSelf && (unicode.IsLetter(rune(b)) || unicode.IsDigit(rune(b)) || strings.IndexByte("!#$&+-.^_`|~", b) >= 0) {
			full.WriteByte(b)
		} else {
			fmt.Fprintf(&full, "%%%02X", b)
		}
	}
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, plain, full.String())
}

func (s *Server) HandleDownloadComic(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.noteComicServed(id)
	absPath, err := s.resolveComicPath(id)
	if err != nil {
		s.writeNotFound(w, id, err)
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
	case ".cbz", ".zip":
		contentType = "application/x-cbz"
	case ".cbr", ".rar":
		contentType = "application/x-cbr"
	case ".cb7":
		contentType = "application/x-cb7"
	case ".cbt":
		contentType = "application/x-cbt"
	case ".pdf":
		contentType = "application/pdf"
	case ".epub":
		contentType = "application/epub+zip"
	}

	if err := bringHere(absPath); err != nil {
		s.writeNotOpened(w, absPath, err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))
	w.Header().Set("Content-Disposition", saveAs(filepath.Base(absPath)))

	http.ServeFile(w, r, absPath)
}

func (s *Server) HandleComicCover(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.Store != nil {
		if own, err := s.Store.ComicCover(id); serveOwnCover(w, r, own, err) {
			return
		}
	}
	name := store.CoverFile("comic", id)
	stamp := ""
	absPath, now, ok := s.fileNow(id)
	if ok {
		s.noticeSwap(id, absPath, now)
		stamp = noteStamp(now.Size, now.MTime)
	} else if s.Store != nil {
		f := s.Store.IssueStamp(id)
		stamp = noteStamp(f.Size, f.MTime)
	}
	// One of another file is made again before it is shown, when that can be.
	if !(ok && s.coverOfAnother(name, stamp)) && s.serveSavedCover(w, r, name, stamp, func() { s.Covers.ask(id) }) {
		return
	}
	if !ok {
		var err error
		if absPath, err = s.resolveComicPath(id); err != nil {
			s.writeNotFound(w, id, err)
			return
		}
	}
	s.serveNewCover(w, r, name, absPath, stamp, func() (coverPicture, error) { return comicCover(absPath) })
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

	// An ending they typed is taken off; the file keeps its own.
	filename, err := rename.TypedFile(req.Name, filepath.Ext(relPath))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	done, ok := s.holdFiles(w)
	if !ok {
		return
	}
	defer done()

	// A file in a downloader's twin folder keeps its name: Mylar tracks it
	// by path and would re-download it.
	if s.isTwinFolderComic(id) {
		writeJSONError(w, http.StatusConflict, "comic is in a downloader's twin folder; merge the folders first")
		return
	}

	// Another root can hold a file with this id; it would be renamed in the
	// offline one's place.
	if dir, _, err := s.Store.ComicDir(id); err == nil && store.FolderOffline(dir) {
		writeJSONError(w, http.StatusConflict, store.OfflineRefusal)
		return
	}

	old := filepath.Base(relPath)
	batch := s.renames(fmt.Sprintf("Comic %s", old))
	newID, err := batch.Comic(id, filename)
	if errors.Is(err, store.ErrNotFound) { // no scan has seen it yet
		path, perr := s.resolveComicPath(id)
		if perr != nil {
			writeJSONError(w, http.StatusNotFound, "comic not found")
			return
		}
		root := strings.TrimSuffix(path, string(filepath.Separator)+filepath.Clean(relPath))
		newID, err = batch.Unlisted(root, path, filename)
	}
	if err != nil {
		s.writeNotRenamed(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"id":   newID,
		"name": filename,
	})
}

// isTwinFolderComic reports whether comic id lives in a twin folder of its
// series (store.InTwinFolder). An id with no issue row is not.
func (s *Server) isTwinFolderComic(id string) bool {
	if s.Store == nil {
		return false
	}
	_, twin, err := s.Store.ComicDir(id)
	return err == nil && twin
}

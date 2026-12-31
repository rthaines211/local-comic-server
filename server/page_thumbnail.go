package server

import (
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/rthaines211/gutter-server/moves"
	"github.com/rthaines211/gutter-server/store"
)

// pageThumbDir is where a comic's page thumbnails are kept.
func (s *Server) pageThumbDir(id string) string {
	return pageThumbDir(s.CoverDir, id)
}

func pageThumbDir(coverDir, id string) string {
	return filepath.Join(pageThumbsRoot(coverDir), pageThumbName(id))
}

func pageThumbsRoot(coverDir string) string {
	if coverDir == "" {
		coverDir = os.TempDir()
	}
	return filepath.Join(coverDir, "page_thumbs")
}

func pageThumbName(id string) string { return moves.PageThumbName(id) }

// HandlePageThumbnail serves a 300px-wide JPEG of one page, cached on disk
// under CoverDir/page_thumbs/<hex(sha256(id))>/<num>.jpg. The id is hashed
// because base64 ids can exceed the 255-byte filename limit.
func (s *Server) HandlePageThumbnail(w http.ResponseWriter, r *http.Request) {
	s.notePageServed() // let the tagger worker yield while the user scrubs
	defer readsPage()()
	id := r.PathValue("id")
	numStr := r.PathValue("num")
	num, err := strconv.Atoi(numStr)
	if err != nil || num < 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid page number")
		return
	}
	dir := s.pageThumbDir(id)
	thumb := filepath.Join(dir, strconv.Itoa(num)+".jpg")

	// The preview says which file it is from. A better scan often has an older
	// date than the one it replaces, so any other date or size counts. When the
	// comic is away, or its drive slow to say, the preview will do.
	if note, saved := noteOf(thumb); saved {
		_, now, ok := s.fileNow(id)
		if !ok || note == previewNote(now) {
			notePreviewUsed(dir)
			if !keepFor(w, r, id, numStr, note) {
				serveThumb(w, thumb)
			}
			return
		}
	}
	absPath, err := s.resolveComicPath(id)
	if err != nil {
		s.writeNotFound(w, id, err)
		return
	}
	stamp := statStamp(absPath) // before it is read

	cached, err := getArchive(absPath)
	if err != nil {
		s.writeNotOpened(w, absPath, err)
		return
	}
	defer cached.release()
	rc, _, err := cached.pageAt(num)
	if err != nil {
		s.writeNoPage(w, cached, num, err)
		return
	}
	defer rc.Close()

	data, err := thumbnail(rc)
	if err != nil {
		log.Printf("no preview of page %d of %s: %v", num, absPath, err)
		writeJSONError(w, http.StatusUnprocessableEntity, "page is not a decodable image")
		return
	}
	note := previewNote(stamp)
	data = withNote(data, note)
	err = os.MkdirAll(dir, 0o755)
	if err == nil {
		err = saveWhole(thumb, data)
	}
	if err != nil {
		log.Printf("page previews: %v", err) // served all the same
	} else {
		s.previewSaved(len(data))
	}
	if keepFor(w, r, id, numStr, note) {
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Write(data)
}

// previewNote is kept in a preview, as coverNote is in a cover.
func previewNote(f store.FileStamp) string { return "lcs-page 1 " + noteStamp(f.Size, f.MTime) }

func serveThumb(w http.ResponseWriter, path string) {
	f, err := os.Open(path)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/jpeg")
	io.Copy(w, f)
}

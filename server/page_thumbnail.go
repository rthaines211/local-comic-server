package server

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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

func pageThumbName(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

// HandlePageThumbnail serves a 300px-wide JPEG of one page, cached on disk
// under CoverDir/page_thumbs/<hex(sha256(id))>/<num>.jpg. The id is hashed
// because base64 ids can exceed the 255-byte filename limit.
func (s *Server) HandlePageThumbnail(w http.ResponseWriter, r *http.Request) {
	s.notePageServed() // let the tagger worker yield while the user scrubs
	id := r.PathValue("id")
	num, err := strconv.Atoi(r.PathValue("num"))
	if err != nil || num < 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid page number")
		return
	}
	dir := s.pageThumbDir(id)
	thumb := filepath.Join(dir, strconv.Itoa(num)+".jpg")

	absPath, resolveErr := s.resolveComicPath(id)
	if ts, err := os.Stat(thumb); err == nil {
		// A missing archive with a cached thumbnail serves the cache.
		fresh := resolveErr != nil
		if !fresh {
			if as, err := os.Stat(absPath); err == nil {
				fresh = !as.ModTime().After(ts.ModTime())
			}
		}
		if fresh {
			notePreviewUsed(dir)
			serveThumb(w, thumb)
			return
		}
	}
	if resolveErr != nil {
		s.writeNotFound(w, id, resolveErr)
		return
	}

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
	err = os.MkdirAll(dir, 0o755)
	if err == nil {
		err = saveWhole(thumb, data)
	}
	if err != nil {
		log.Printf("page previews: %v", err) // served all the same
	} else {
		s.previewSaved(len(data))
	}
	thumbHeaders(w)
	w.Write(data)
}

func serveThumb(w http.ResponseWriter, path string) {
	f, err := os.Open(path)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	defer f.Close()
	thumbHeaders(w)
	io.Copy(w, f)
}

func thumbHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
}

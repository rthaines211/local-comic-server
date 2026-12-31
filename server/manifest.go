package server

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/rthaines211/gutter-server/archive"
)

type manifestPage struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type manifest struct {
	Pages []manifestPage `json:"pages"`
	// Zoom is the ?zoom= that gives a page sharper, for a PDF.
	Zoom int `json:"zoom,omitempty"`
}

// HandleComicManifest returns each page's pixel size, indexed like /pages/{num}.
func (s *Server) HandleComicManifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	absPath, _, err := s.comicToRead(id)
	if err != nil {
		s.writeNotFound(w, id, err)
		return
	}
	stamp := fileStamp(absPath)
	if stamp == "" {
		writeJSONError(w, http.StatusNotFound, "comic not found")
		return
	}
	key := "manifest:" + id + ":" + stamp
	sizes, ok := s.Cache.Get(key)
	if !ok {
		saved := filepath.Join(s.pageThumbDir(id), sizesFile)
		if m := savedSizes(saved, stamp); m != nil {
			sizes = *m
			s.Cache.Set(key, sizes)
		} else {
			cached, err := getArchive(absPath)
			if err != nil {
				s.writeNotOpened(w, absPath, err)
				return
			}
			defer cached.release()
			m, read := measure(cached)
			sizes = m
			if read > 0 { // none: its drive is away, so ask again next time
				s.Cache.Set(key, sizes)
			}
			if read > 0 && read == len(m.Pages) && s.CoverDir != "" {
				saveSizes(saved, stamp, m)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(sizes)
}

// measure asks every page's size. read is how many pages could be read.
func measure(c *cachedArchive) (m manifest, read int) {
	c.mu.RLock()
	m.Pages = make([]manifestPage, c.reader.PageCount())
	if _, ok := c.reader.(*archive.PDFReader); ok {
		m.Zoom = archive.PDFZoom
	}
	c.mu.RUnlock()
	for i := range m.Pages {
		if w, h, ok := c.pageSize(i); ok {
			read++
			m.Pages[i] = manifestPage{w, h}
		}
	}
	return m, read
}

// sizesFile keeps a comic's page sizes beside the previews of its pages, and is
// cleared with them. Measuring means looking into every page, which takes a
// while for a thick book on a slow drive.
const sizesFile = "sizes.json"

// keptSizes is what is in it. For says which file they are of, and which way of
// listing its pages.
type keptSizes struct {
	For string `json:"for"`
	manifest
}

func savedSizes(path, stamp string) *manifest {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil // not measured yet
	}
	var kept keptSizes
	if json.Unmarshal(data, &kept) != nil || kept.For != pagesHow+" "+stamp || len(kept.Pages) == 0 {
		return nil
	}
	return &kept.manifest
}

func saveSizes(path, stamp string, m manifest) {
	data, err := json.Marshal(keptSizes{pagesHow + " " + stamp, m})
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = saveWhole(path, data)
	}
	if err != nil {
		log.Printf("page sizes: %v", err) // measured again next time
	}
}

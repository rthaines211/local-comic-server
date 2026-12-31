package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
)

type manifestPage struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// HandleComicManifest returns each page's pixel size, indexed like /pages/{num}.
func (s *Server) HandleComicManifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	absPath, err := s.resolveComicPath(id)
	if err != nil {
		s.writeNotFound(w, id, err)
		return
	}
	st, err := os.Stat(absPath)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	key := "manifest:" + id + ":" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	pages, ok := s.Cache.Get(key)
	if !ok {
		cached, err := getArchive(absPath)
		if err != nil {
			s.writeNotOpened(w, absPath, err)
			return
		}
		defer cached.release()
		cached.mu.RLock()
		out := make([]manifestPage, cached.reader.PageCount())
		cached.mu.RUnlock()
		read := 0
		for i := range out {
			w, h, ok := cached.pageSize(i)
			if ok {
				read++
				out[i] = manifestPage{w, h}
			}
		}
		pages = out
		if read > 0 { // none: its drive is away, so ask again next time
			s.Cache.Set(key, pages)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(map[string]any{"pages": pages})
}

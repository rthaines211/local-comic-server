package server

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/rthaines211/gutter-server/store"
	"github.com/rthaines211/gutter-server/writeback"
)

type sourceInfo struct {
	Path        string `json:"path"`
	Online      bool   `json:"online"`
	Writable    bool   `json:"writable"`
	SeriesCount int    `json:"series_count"`
}

// HandleSources reports each configured library folder, in registered-root order (ComicDirs if none registered),
// with its online/writable state and series count.
func (s *Server) HandleSources(w http.ResponseWriter, r *http.Request) {
	// The roots the scanner uses (admin add/remove-dir applies on restart).
	dirs := store.LibraryRoots()
	if len(dirs) == 0 {
		dirs = s.ComicDirs
	}
	// A folder inside another isn't a root (UseLibraryRoots), but the user
	// chose it, so it is listed, with the series in it.
	for _, d := range s.ComicDirs {
		if root, ok := store.RootOf(d); ok && root != filepath.Clean(d) {
			dirs = append(dirs, filepath.Clean(d))
		}
	}
	counts := map[string]int{}
	if s.Store != nil {
		all, err := s.Store.ListShownSeries()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, se := range all {
			in := ""
			for _, d := range dirs {
				if rel, err := filepath.Rel(d, se.FolderPath); err == nil && filepath.IsLocal(rel) && len(d) > len(in) {
					in = d
				}
			}
			counts[in]++
		}
		// A series that goes on in another folder counts in both.
		spread, err := s.Store.SpreadSeries()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for root, ids := range spread {
			counts[root] += len(ids)
		}
	}
	out := make([]sourceInfo, 0, len(dirs))
	for _, dir := range dirs {
		online := false
		if !store.RootOffline(dir) {
			_, err := os.ReadDir(dir)
			online = err == nil
		}
		out = append(out, sourceInfo{dir, online, online && writeback.Writable([]string{dir}), counts[dir]})
	}
	writeJSON(w, out)
}

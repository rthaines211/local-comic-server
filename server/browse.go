package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/rthaines211/gutter-server/store"
)

type BrowseItem struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Size     int64  `json:"size,omitempty"`
	CoverURL string `json:"cover_url,omitempty"`
	Path     string `json:"path"`
}

var comicExts = map[string]bool{
	".cbz":  true,
	".cbr":  true,
	".cb7":  true,
	".cbt":  true,
	".pdf":  true,
	".epub": true,
}

// packedExts are the endings of files that can be a comic nobody renamed, and
// anything else as well. Only the ones a scan listed are comics.
var packedExts = map[string]bool{".zip": true, ".rar": true}

func isComicName(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return comicExts[ext] || packedExts[ext]
}

func (s *Server) HandleBrowse(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery == "" && s.Store != nil {
		s.browseLibrary(w, lentTo(r))
		return
	}
	if lentTo(r) != nil {
		writeJSONError(w, http.StatusForbidden, lentLooks) // folders show what else there is
		return
	}
	relPath := r.URL.Query().Get("path")
	cleaned := filepath.Clean(relPath)
	if !staysInside(cleaned) {
		writeJSONError(w, http.StatusBadRequest, "invalid path")
		return
	}

	var items []BrowseItem
	for _, root := range s.comicDirs() {
		if store.RootOffline(root) {
			continue
		}
		absPath := filepath.Join(root, cleaned)
		absResolved, err := filepath.Abs(absPath)
		if err != nil || !strings.HasPrefix(absResolved, root) {
			writeJSONError(w, http.StatusBadRequest, "invalid path")
			return
		}
		entries, err := os.ReadDir(absPath)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if leftOutFolder(name) {
				continue
			}
			isDir := entry.IsDir()
			if isLink(entry.Type()) {
				fi, err := os.Stat(filepath.Join(absPath, name))
				isDir = err == nil && fi.IsDir()
			}
			if isDir && leftOutBy(filepath.Join(absPath, name), filepath.Join(absPath, name)) != "" {
				continue
			}
			if isDir {
				items = append(items, BrowseItem{
					Name: name, Type: "dir",
					Path: filepath.Join(cleaned, name),
				})
			} else if comicExts[strings.ToLower(filepath.Ext(name))] ||
				isComicName(name) && s.Store != nil && s.Store.ComicExists(pathToID(filepath.Join(cleaned, name))) {
				info, _ := entry.Info()
				var size int64
				if info != nil {
					size = info.Size()
				}
				comicPath := filepath.Join(cleaned, name)
				items = append(items, BrowseItem{
					Name: name, Type: "comic", Size: size,
					CoverURL: "/comics/" + pathToID(comicPath) + "/cover",
					Path:     comicPath,
				})
			}
		}
	}

	sortBrowse(items)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(items)
}

// browseLibrary answers GET /browse from the library file, without a look at the
// comics. Every SpinRack asks this twice a minute to know if LCS is there, and a
// network drive that sleeps or hangs would say no for it.
func (s *Server) browseLibrary(w http.ResponseWriter, l *lentSet) {
	paths, err := s.Store.ComicPaths()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	items := []BrowseItem{}
	seen := map[string]bool{}
	for _, p := range paths {
		if l != nil {
			if series, err := s.Store.SeriesIDForComic(pathToID(p)); err != nil || !l.shows(series) {
				continue
			}
		}
		name, _, inFolder := strings.Cut(p, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		item := BrowseItem{Name: name, Path: name, Type: "dir"}
		if !inFolder {
			item.Type, item.CoverURL = "comic", "/comics/"+pathToID(name)+"/cover"
		}
		items = append(items, item)
	}
	sortBrowse(items)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(items)
}

func sortBrowse(items []BrowseItem) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Type != items[j].Type {
			return items[i].Type == "dir"
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
}

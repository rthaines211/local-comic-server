package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"

	"github.com/rthaines211/gutter-server/moves"
	"github.com/rthaines211/gutter-server/rename"
	"github.com/rthaines211/gutter-server/store"
)

// HandleRenameFolder handles PUT /series/{id}/rename-folder.
// It renames the series folder on disk, where it is, and migrates all IDs in the
// DB: those of the series, its comics, and the series in folders inside it.
func (s *Server) HandleRenameFolder(w http.ResponseWriter, r *http.Request) {
	seriesID := r.PathValue("id")

	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	newName, err := rename.TypedFolder(body.Name)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	done, ok := s.holdFiles(w)
	if !ok {
		return
	}
	defer done()

	series, err := s.Store.GetSeries(seriesID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	} else if err != nil {
		writeInternalError(w, err)
		return
	}
	if !s.renamable(w, series) {
		return
	}
	issues, err := s.Store.IssuesForTemplateRename(seriesID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if len(issues) == 0 {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	// A series that also reads a downloader's twin folder keeps its folder: the
	// rename could change the series id under the twin's issues.
	if twin, err := s.Store.HasTwinFolder(seriesID); err != nil {
		writeInternalError(w, err)
		return
	} else if twin {
		writeJSONError(w, http.StatusConflict, "series also reads from a twin folder; merge the folders first")
		return
	}

	id, name := seriesID, newName
	if old := filepath.Base(series.FolderPath); newName != old {
		// The folder the library lists, not another of its name.
		if s.seriesFolder(series) == "" {
			writeJSONError(w, http.StatusNotFound, "series folder not found on disk")
			return
		}
		id, name, err = s.renames(fmt.Sprintf("Folder %s", old)).Folder(seriesID, newName)
		if err != nil {
			s.writeNotRenamed(w, err)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"id": id, "name": name})
}

// renames starts a batch of renames, which can be undone as one.
func (s *Server) renames(what string) *moves.Batch {
	return moves.Start(s.Store, s.comicDirs(), s.CoverDir, what)
}

// renamable answers the request when a series' folder and comics can't be
// renamed at all.
func (s *Server) renamable(w http.ResponseWriter, series *store.Series) bool {
	refusal := ""
	if store.FolderOffline(series.FolderPath) {
		refusal = store.OfflineRefusal
	} else if store.IsLoose(series.FolderPath) {
		refusal = store.LooseRefusal
	} else if joined, err := s.Store.JoinedSeries(series.ID); err != nil {
		writeInternalError(w, err)
		return false
	} else if joined {
		refusal = store.JoinedRefusal
	}
	if refusal != "" {
		writeJSONError(w, http.StatusConflict, refusal)
	}
	return refusal == ""
}

// writeNotRenamed answers for a rename that didn't happen: with the reason, when
// there is one for the person.
func (s *Server) writeNotRenamed(w http.ResponseWriter, err error) {
	var no moves.Refusal
	if errors.As(err, &no) {
		writeJSONError(w, http.StatusConflict, no.Error())
		return
	}
	log.Printf("rename: %v", err)
	writeJSONError(w, http.StatusInternalServerError, "rename failed")
}

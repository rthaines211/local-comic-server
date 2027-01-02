package server

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// copiesWait is how long a choice waits for its first copy; a large library on a
// slow disk goes on after it.
var copiesWait = 15 * time.Second

// HandleCopies serves GET /library/copies.
func (s *Server) HandleCopies(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.Store.CopiesElsewhere())
}

// HandleSetCopies serves PUT /library/copies: the folder on another disk that gets
// the nightly copies too. The answer says how the first copy went.
func (s *Server) HandleSetCopies(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dir *string `json:"dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Dir == nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	dir := strings.TrimSpace(*body.Dir)
	if s.Admin == nil || s.Admin.Config == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "this server has no settings to save it in")
		return
	}
	if dir != "" {
		if !filepath.IsAbs(dir) {
			writeJSONError(w, http.StatusBadRequest, "Type the whole path of the folder, from the first /.")
			return
		}
		dir = filepath.Clean(dir)
		if data := filepath.Dir(s.Admin.Config.DBPath); dir == filepath.Clean(data) || inside(dir, filepath.Join(data, "db-backups")) {
			writeJSONError(w, http.StatusBadRequest, "LCS keeps its library there already. Choose a folder on another disk.")
			return
		}
		there := make(chan bool, 1)
		go func() { // a network drive can hang
			fi, err := os.Stat(dir)
			there <- err == nil && fi.IsDir()
		}()
		select {
		case ok := <-there:
			if !ok {
				writeJSONError(w, http.StatusBadRequest, "There is no folder "+dir+". Connect the disk, or choose another.")
				return
			}
		case <-time.After(driveAnswerTime):
			writeJSONError(w, http.StatusBadRequest, "That disk isn't answering. Connect it again.")
			return
		}
	}
	if err := s.Admin.Config.SetBackupDir(dir); err != nil {
		log.Printf("copies: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "the folder couldn't be saved")
		return
	}
	select {
	case <-s.Store.ChangeCopiesDir(dir):
	case <-time.After(copiesWait):
	case <-r.Context().Done():
	}
	writeJSON(w, s.Store.CopiesElsewhere())
}

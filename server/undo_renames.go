package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/rthaines211/gutter-server/moves"
)

// HandleLastRenames handles GET /renames/last: the latest renames that can be
// undone, as one batch, or null.
func (s *Server) HandleLastRenames(w http.ResponseWriter, r *http.Request) {
	last, err := s.Store.LastRenameBatch()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	var batch map[string]any
	if last != nil {
		batch = map[string]any{"id": last.ID, "at": last.At.UTC().Format(time.RFC3339), "what": last.What, "count": last.Count}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"batch": batch})
}

// HandleUndoRenames handles POST /renames/undo with the id of that batch.
func (s *Server) HandleUndoRenames(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == 0 {
		writeJSONError(w, http.StatusBadRequest, "id required")
		return
	}
	done, ok := s.holdFiles(w)
	if !ok {
		return
	}
	defer done()
	rep, err := moves.UndoLast(s.Store, s.CoverDir, body.ID)
	var no moves.Refusal
	if errors.As(err, &no) {
		writeJSONError(w, http.StatusConflict, no.Error())
		return
	} else if err != nil {
		writeInternalError(w, err)
		return
	}
	errs := rep.Errors
	if errs == nil {
		errs = []string{}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"undone": rep.Undone, "errors": errs})
}

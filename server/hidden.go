package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/rthaines211/gutter-server/store"
)

// A series someone hid is on no shelf and in no list, here or on a device
// (store/hidden.go). Only this list has it.

type hiddenSeries struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Publisher  string `json:"publisher"`
	Year       int    `json:"year"`
	IssueCount int    `json:"issue_count"`
	FolderPath string `json:"folder_path"`
	CoverURL   string `json:"cover_url"`
}

// HandleListHidden serves GET /library/hidden.
func (s *Server) HandleListHidden(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListHiddenSeries()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	extras := s.enrichmentExtras()
	out := make([]hiddenSeries, len(list))
	for i, sr := range list {
		if e, ok := extras[sr.ID]; ok {
			sr = mergeSeries(sr, e)
		}
		out[i] = hiddenSeries{ID: sr.ID, Name: sr.Name, Publisher: sr.Publisher, Year: sr.Year,
			IssueCount: sr.IssueCount, FolderPath: store.DiskFolder(sr.FolderPath)}
		if sr.CoverPath != "" {
			out[i].CoverURL = "/library/" + sr.ID + "/cover"
		}
	}
	writeJSON(w, map[string]any{"series": out})
}

// HandleSetHidden serves PUT /library/hidden: {"series_ids": [...], "hidden": true}
// hides these series, and false shows them again. Files, places and lists stay as
// they are.
func (s *Server) HandleSetHidden(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SeriesIDs []string `json:"series_ids"`
		Hidden    *bool    `json:"hidden"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Hidden == nil || len(req.SeriesIDs) == 0 {
		writeJSONError(w, http.StatusBadRequest, "series_ids and hidden are needed")
		return
	}
	switch err := s.Store.SetSeriesHidden(req.SeriesIDs, *req.Hidden); {
	case errors.Is(err, store.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "series not found")
	case errors.Is(err, store.ErrShownInside):
		writeJSONError(w, http.StatusConflict, "These annuals are shown inside another series. Hide that one, or take them out of it first.")
	case err != nil:
		writeInternalError(w, err)
	default:
		writeJSON(w, map[string]string{"status": "ok"})
	}
}

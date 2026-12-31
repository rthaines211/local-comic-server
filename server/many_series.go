package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// maxMany is how many series one request can change.
const maxMany = 20000

// HandlePatchManySeries gives several series the same publisher, people or genres.
// The answer's change is for POST /changes/{id}/undo.
func (s *Server) HandlePatchManySeries(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SeriesIDs []string  `json:"series_ids"`
		Publisher *string   `json:"publisher"`
		Writer    *string   `json:"writer"`
		Penciller *string   `json:"penciller"`
		Genres    *[]string `json:"genres"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if len(req.SeriesIDs) == 0 || len(req.SeriesIDs) > maxMany {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("series_ids required, at most %d", maxMany))
		return
	}
	if req.Publisher == nil && req.Writer == nil && req.Penciller == nil && req.Genres == nil {
		writeJSONError(w, http.StatusBadRequest, "empty patch")
		return
	}
	if req.Publisher != nil {
		canon := metadata.CanonicalPublisher(*req.Publisher)
		req.Publisher = &canon
	}
	change, done, err := s.Store.UpdateManySeries(req.SeriesIDs, store.ManyPatch{
		Publisher: req.Publisher, Writer: req.Writer, Penciller: req.Penciller, Genres: req.Genres})
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	// Only noted down: they go into the comics where that is turned on.
	var comics []string
	for _, id := range done {
		ids, err := s.Store.IssueIDsForSeries(id)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		comics = append(comics, ids...)
	}
	if len(comics) > 0 {
		if err := s.Store.EnqueueWriteback(comics...); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	writeJSON(w, map[string]any{"change": change, "done": done})
}

type missingSeries struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// HandleMissingDetails lists the series and comics that lack what most have.
func (s *Server) HandleMissingDetails(w http.ResponseWriter, r *http.Request) {
	rows, err := s.libraryRows()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	out := struct {
		Publisher []missingSeries  `json:"publisher"`
		Year      []missingSeries  `json:"year"`
		Number    []store.NoNumber `json:"number"`
	}{Publisher: []missingSeries{}, Year: []missingSeries{}}
	slices.SortStableFunc(rows, func(a, b libraryRow) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	for _, row := range rows {
		is := missingSeries{row.ID, row.Name}
		if strings.TrimSpace(row.Publisher) == "" {
			out.Publisher = append(out.Publisher, is)
		}
		if row.Year == 0 {
			out.Year = append(out.Year, is)
		}
	}
	if out.Number, err = s.Store.ListWithoutNumber(); err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, out)
}

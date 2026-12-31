package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

var validFormats = map[string]bool{
	"": true, "single": true, "annual": true, "one-shot": true,
	"tpb": true, "hc": true, "omnibus": true,
}

func (s *Server) HandlePatchComicMetadata(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Title     *string `json:"title"`
		Summary   *string `json:"summary"`
		Number    *string `json:"number"`
		Format    *string `json:"format"`
		Writer    *string `json:"writer"`
		Penciller *string `json:"penciller"`
		CoverDate *string `json:"cover_date"`

		Inker       *string `json:"inker"`
		Colorist    *string `json:"colorist"`
		Letterer    *string `json:"letterer"`
		CoverArtist *string `json:"cover_artist"`
		Editor      *string `json:"editor"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid body")
		return
	}
	people := map[string]string{}
	for field, names := range map[string]*string{"inker": req.Inker, "colorist": req.Colorist, "letterer": req.Letterer,
		"cover_artist": req.CoverArtist, "editor": req.Editor} {
		if names != nil {
			people[field] = *names
		}
	}
	// Reject all-nil patches at the HTTP layer so we don't bump updated_at pointlessly.
	if req.Title == nil && req.Summary == nil && req.Number == nil &&
		req.Format == nil && req.Writer == nil && req.Penciller == nil && req.CoverDate == nil && len(people) == 0 {
		writeJSONError(w, http.StatusBadRequest, "empty patch")
		return
	}
	if req.Format != nil && !validFormats[strings.ToLower(*req.Format)] {
		writeJSONError(w, http.StatusBadRequest, "invalid format")
		return
	}
	if req.CoverDate != nil {
		date, ok := typedDate(*req.CoverDate)
		if !ok {
			writeJSONError(w, http.StatusBadRequest, "Type the date as 2016-06-15, or only 2016-06 or 2016, or leave it empty.")
			return
		}
		req.CoverDate = &date
	}
	seriesID, err := s.Store.SeriesIDForComic(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "comic not found")
		return
	}
	patch := store.IssueMetadataPatch{
		Title:     req.Title,
		Summary:   req.Summary,
		Number:    req.Number,
		Format:    req.Format,
		Writer:    req.Writer,
		Penciller: req.Penciller,
		CoverDate: req.CoverDate,
		People:    people,
	}
	renumbered := false
	if req.Number != nil && s.Admin != nil {
		was, err := s.Store.GetIssue(id)
		renumbered = err == nil && parse.NormalizeNumber(was.Number) != parse.NormalizeNumber(*req.Number)
	}
	if err := s.Store.UpdateIssueMetadata(id, patch); err != nil {
		writeInternalError(w, err)
		return
	}
	if renumbered {
		// The number is saved, so a failure here is no failure of the edit.
		if err := s.Admin.Renumbered(context.WithoutCancel(r.Context()), seriesID, id); err != nil {
			log.Printf("details for the new number of %s: %v", id, err)
		}
	}
	if err := s.Store.EnqueueWriteback(id); err != nil {
		writeInternalError(w, err)
		return
	}
	s.Store.TouchSeries(seriesID)
	w.WriteHeader(http.StatusNoContent)
}

// typedDate is a date as it is kept, and whether it is one.
func typedDate(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", true
	}
	for _, layout := range []string{"2006-1-2", "2006-1", "2006"} {
		if t, err := time.Parse(layout, text); err == nil && t.Year() >= 1800 && t.Year() <= 2200 {
			return t.Format(strings.ReplaceAll(strings.ReplaceAll(layout, "-1", "-01"), "-2", "-02")), true
		}
	}
	return "", false
}

func (s *Server) HandlePatchSeriesMetadata(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Name        *string   `json:"name"`
		Publisher   *string   `json:"publisher"`
		Writer      *string   `json:"writer"`
		Penciller   *string   `json:"penciller"`
		Description *string   `json:"description"`
		Year        *int      `json:"year"`
		Genres      *[]string `json:"genres"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid body")
		return
	}
	// Reject all-nil patches at the HTTP layer.
	if req.Name == nil && req.Publisher == nil && req.Writer == nil &&
		req.Penciller == nil && req.Description == nil && req.Year == nil && req.Genres == nil {
		writeJSONError(w, http.StatusBadRequest, "empty patch")
		return
	}
	if req.Name != nil {
		if *req.Name = strings.TrimSpace(*req.Name); *req.Name == "" {
			writeJSONError(w, http.StatusBadRequest, "A series needs a name.")
			return
		}
	}
	// 0 is no year.
	if req.Year != nil && *req.Year != 0 && (*req.Year < 1800 || *req.Year > 2200) {
		writeJSONError(w, http.StatusBadRequest, "Type the year with four digits, or leave it empty.")
		return
	}
	issueIDs, err := s.Store.IssueIDsForSeries(id)
	if err != nil || len(issueIDs) == 0 {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	// Canonicalize a supplied publisher; nil (field absent) stays nil so the
	// patch semantics are unchanged.
	if req.Publisher != nil {
		canon := metadata.CanonicalPublisher(*req.Publisher)
		req.Publisher = &canon
	}
	patch := store.SeriesMetadataPatch{
		Name:        req.Name,
		Publisher:   req.Publisher,
		Writer:      req.Writer,
		Penciller:   req.Penciller,
		Description: req.Description,
		Year:        req.Year,
		Genres:      req.Genres,
	}
	if err := s.Store.UpdateSeriesMetadata(id, patch); err != nil {
		writeInternalError(w, err)
		return
	}
	if err := s.Store.EnqueueWriteback(issueIDs...); err != nil {
		writeInternalError(w, err)
		return
	}
	s.Store.TouchSeries(id)
	if s.Admin != nil && (req.Name != nil || req.Year != nil) {
		s.Admin.MatchAgain(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

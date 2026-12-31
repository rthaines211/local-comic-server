package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// HandleSeriesDetails tells where a series' details come from: its match, and
// what someone typed. Sizes are the comics' files, in bytes, by comic id, also
// those of the annuals shown in the series; one not noted yet is left out.
func (s *Server) HandleSeriesDetails(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sr, err := s.Store.GetSeries(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	var out struct {
		admin.MatchInfo
		Typed  []string            `json:"typed"`
		Issues map[string][]string `json:"issues"`
		Sizes  map[string]int64    `json:"sizes"`
		// The comic whose cover someone picked for the series.
		CoverComic string `json:"cover_comic,omitempty"`
	}
	out.CoverComic = sr.ChosenCover
	if s.Admin != nil {
		if out.MatchInfo, err = s.Admin.MatchInfo(id); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	if out.Typed, out.Issues, err = s.Store.TypedFields(id); err != nil {
		writeInternalError(w, err)
		return
	}
	if out.Sizes, err = s.Store.FileSizes(id); err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, out)
}

// handBack reads which fields to hand back, and has the match's own details of
// the series ready. apply is nil when it has answered already.
func (s *Server) handBack(w http.ResponseWriter, r *http.Request, seriesID string, can []string) (fields []string, apply func() error) {
	var req struct {
		Fields []string `json:"fields"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Fields) == 0 ||
		slices.ContainsFunc(req.Fields, func(f string) bool { return !slices.Contains(can, f) }) {
		writeJSONError(w, http.StatusBadRequest, "invalid fields")
		return nil, nil
	}
	sr, err := s.Store.GetSeries(seriesID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return nil, nil
	}
	if store.FolderOffline(sr.FolderPath) {
		writeJSONError(w, http.StatusConflict, "The series' folder is offline.")
		return nil, nil
	}
	apply = func() error { return nil }
	// Only the files say these.
	ownOnly := !slices.ContainsFunc(req.Fields, func(f string) bool {
		return f != "number" && f != "format" && f != "genres" && !slices.Contains(store.PeopleFields, f)
	})
	if s.Admin != nil && !ownOnly {
		if apply, err = s.Admin.DetailsAgain(seriesID); err != nil {
			admin.DetailsError(w, err)
			return nil, nil
		}
	}
	return req.Fields, apply
}

// HandleResetSeriesMetadata takes back what someone typed about a series.
func (s *Server) HandleResetSeriesMetadata(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	fields, apply := s.handBack(w, r, id, store.SeriesFields)
	if apply == nil {
		return
	}
	if err := s.Store.UntypeSeries(id, fields); err != nil {
		writeInternalError(w, err)
		return
	}
	s.readAgain(id)
	if err := apply(); err != nil {
		writeInternalError(w, err)
		return
	}
	ids, err := s.Store.IssueIDsForSeries(id)
	if err == nil {
		err = s.Store.EnqueueWriteback(ids...)
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.Store.TouchSeries(id)
	if s.Admin != nil && slices.Contains(fields, "year") {
		s.Admin.MatchAgain(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// readAgainTime is how long someone waits for what the comics say. The rest is
// read in the background.
const readAgainTime = 5 * time.Second

func (s *Server) readAgain(seriesID string) {
	unread, err := s.Store.ListUnreadFiles()
	if err != nil {
		log.Printf("details: %v", err)
		return
	}
	unread = slices.DeleteFunc(unread, func(u store.UnreadSeries) bool { return u.ID != seriesID })
	enough := time.Now().Add(readAgainTime)
	if err := readThese(s.Store, unread, readsAtOnce, func() bool { return time.Now().After(enough) }); err != nil {
		log.Printf("details: %v", err)
	}
	if s.Details != nil {
		s.Details.Wake()
	}
}

// HandleResetComicMetadata takes back what someone typed about a comic.
func (s *Server) HandleResetComicMetadata(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	was, err := s.Store.GetIssue(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "comic not found")
		return
	}
	fields, apply := s.handBack(w, r, was.SeriesID, store.IssueFields)
	if apply == nil {
		return
	}
	if err := s.Store.UntypeIssue(id, fields); err != nil {
		writeInternalError(w, err)
		return
	}
	now, err := s.Store.GetIssue(id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if s.Admin != nil && parse.NormalizeNumber(was.Number) != parse.NormalizeNumber(now.Number) {
		if err := s.Admin.Renumbered(context.WithoutCancel(r.Context()), was.SeriesID, id); err != nil {
			log.Printf("details for the number of %s: %v", id, err)
		}
	}
	if err := apply(); err != nil {
		writeInternalError(w, err)
		return
	}
	if err := s.Store.EnqueueWriteback(id); err != nil {
		writeInternalError(w, err)
		return
	}
	s.Store.TouchSeries(was.SeriesID)
	w.WriteHeader(http.StatusNoContent)
}

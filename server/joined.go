package server

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// Series that someone made one (store/shown_together.go): "Saga 1-30" and "Saga
// 31-60". Readers see one list of issues, by number.

// splitJoined tells the series joined to seriesID from its annuals.
func (s *Server) splitJoined(seriesID string, children []store.Series) (joined, annuals []store.Series) {
	if len(children) == 0 {
		return nil, nil
	}
	ids, err := s.Store.JoinedTo(seriesID)
	if err != nil {
		return nil, children
	}
	for _, c := range children {
		if slices.Contains(ids, c.ID) {
			joined = append(joined, c)
		} else {
			annuals = append(annuals, c)
		}
	}
	return joined, annuals
}

// joinRuns makes one list of two series' issues, each in its own order. Numbers
// decide. When most of the smaller one's are in the other too, numbers began
// again: then one comes after the other, the older first.
func joinRuns(a, b []IssueResponse) []IssueResponse {
	numbers := func(list []IssueResponse) (nums map[float64]bool, first string) {
		nums = map[float64]bool{}
		for _, i := range list {
			if i.isAnnual {
				continue
			}
			if n, ok := store.NumberToSortBy(i.Number); ok {
				nums[n] = true
			}
			d := yearMonth(i.CoverDate)
			if y := parse.ParseFile(i.Name).Year; d == "" && y > 0 {
				d = yearMonth(strconv.Itoa(y))
			}
			if d != "" && (first == "" || d < first) {
				first = d
			}
		}
		return nums, first
	}
	inA, firstA := numbers(a)
	inB, firstB := numbers(b)
	both := 0
	for n := range inA {
		if inB[n] {
			both++
		}
	}
	if both*2 > min(len(inA), len(inB)) {
		if firstA != "" && firstB != "" && firstB < firstA {
			a, b = b, a
		}
		return slices.Concat(a, b)
	}
	// One without a number stays behind the one before it.
	at := func(list []IssueResponse) []float64 {
		out := make([]float64, len(list))
		last := math.Inf(-1)
		for i, iss := range list {
			if n, ok := store.NumberToSortBy(iss.Number); ok && !iss.isAnnual {
				last = n
			}
			out[i] = last
		}
		return out
	}
	atA, atB := at(a), at(b)
	out := make([]IssueResponse, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if atA[i] <= atB[j] {
			out = append(out, a[i])
			i++
		} else {
			out = append(out, b[j])
			j++
		}
	}
	return slices.Concat(out, a[i:], b[j:])
}

// HandlePutJoinedTo handles PUT /library/{id}/joined-to: {"series_id": "x"} shows
// the comics of this series as part of x. Files, matches and places stay as they are.
func (s *Server) HandlePutJoinedTo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SeriesID string `json:"series_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SeriesID == "" {
		writeJSONError(w, http.StatusBadRequest, "series_id is needed")
		return
	}
	id := r.PathValue("id")
	for _, sid := range []string{id, req.SeriesID} {
		if ok, err := s.Store.SeriesExists(sid); err != nil {
			writeInternalError(w, err)
			return
		} else if !ok {
			writeJSONError(w, http.StatusNotFound, "series not found")
			return
		}
	}
	switch err := s.Store.ShowTogether(id, req.SeriesID); {
	case errors.Is(err, store.ErrCantJoin):
		writeJSONError(w, http.StatusConflict, "These two can't be joined. One of them is hidden, or is shown inside another series already.")
	case err != nil:
		writeInternalError(w, err)
	default:
		s.afterAnnualChange(req.SeriesID, id)
		w.WriteHeader(http.StatusNoContent)
	}
}

// HandleDeleteJoinedTo handles DELETE /library/{id}/joined-to: this series is one of
// its own again, as it was.
func (s *Server) HandleDeleteJoinedTo(w http.ResponseWriter, r *http.Request) {
	switch err := s.Store.ShowApart(r.PathValue("id")); {
	case errors.Is(err, store.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "This series isn't joined to another one.")
		return
	case err != nil:
		writeInternalError(w, err)
		return
	}
	if err := LinkAnnuals(s.Store); err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

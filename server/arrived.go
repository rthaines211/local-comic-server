package server

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
)

// arrivedSeries is a series with new comics.
type arrivedSeries struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Comics int    `json:"comics"`
	// The first of them, and what a person calls it: "Saga #12".
	ComicID string `json:"comic_id"`
	Title   string `json:"title"`
}

type arrivedAnswer struct {
	Comics int `json:"comics"`
	// Series are the ones with the most new comics, at most arrivedMost, of
	// SeriesCount.
	Series      []arrivedSeries `json:"series"`
	SeriesCount int             `json:"series_count"`
	// Latest is what to ask since next time.
	Latest int64 `json:"latest"`
}

const arrivedMost = 5

// HandleArrived tells the Mac app what to put in a notification:
// GET /library/arrived?since=. Without since it only says where to begin. What a
// library's first scan finds isn't news.
func (s *Server) HandleArrived(w http.ResponseWriter, r *http.Request) {
	out := arrivedAnswer{Series: []arrivedSeries{}}
	asked := r.URL.Query().Get("since")
	since, err := strconv.ParseInt(cmp.Or(asked, "0"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "since must be the latest of an earlier answer")
		return
	}
	if out.Latest, err = s.Store.LastArrival(); err != nil {
		writeInternalError(w, err)
		return
	}
	if asked != "" && since < out.Latest {
		if err := s.arrived(since, &out); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

func (s *Server) arrived(since int64, out *arrivedAnswer) error {
	comics, err := s.Store.ListArrived(since)
	if err != nil {
		return err
	}
	in, err := s.Store.AnnualParents()
	if err != nil {
		return err
	}
	at := map[string]int{} // series -> its place in out
	for _, c := range comics {
		id := cmp.Or(in[c.SeriesID], c.SeriesID)
		if _, ok := at[id]; !ok {
			at[id] = len(out.Series)
			out.Series = append(out.Series, arrivedSeries{ID: id, ComicID: c.ComicID})
		}
		out.Series[at[id]].Comics++
		out.Comics++
		out.Latest = max(out.Latest, c.At)
	}
	out.SeriesCount = len(out.Series)
	slices.SortStableFunc(out.Series, func(a, b arrivedSeries) int { return b.Comics - a.Comics })
	out.Series = out.Series[:min(len(out.Series), arrivedMost)]
	for i := range out.Series {
		sr := &out.Series[i]
		sr.Name = s.shownName(sr.ID)
		sr.Title, _ = s.comicTitle(sr.ComicID)
	}
	return nil
}

package server

import (
	"net/http"
	"strconv"
	"time"
)

// HandleStatsYear sums up one calendar year of reading: ?year=2026, or this year.
func (s *Server) HandleStatsYear(w http.ResponseWriter, r *http.Request) {
	year := time.Now().Year()
	if q := r.URL.Query().Get("year"); q != "" {
		y, err := strconv.Atoi(q)
		if err != nil || y < 2000 || y > 9999 {
			writeJSONError(w, http.StatusBadRequest, "year should be a year, such as 2026")
			return
		}
		year = y
	}
	out, err := s.Store.YearSummary(year)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	for i := range out.TopSeries {
		out.TopSeries[i].CoverURL = "/library/" + out.TopSeries[i].SeriesID + "/cover"
	}
	writeJSON(w, out)
}

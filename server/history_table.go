package server

import (
	"net/http"
	"strconv"
	"time"
)

// HandleHistoryTable answers with the whole reading history as an Excel workbook:
// a page with each time something was read and a page with each comic. Times are
// this computer's. The comics of hidden series are left out, and X-Left-Out says
// how many, so that a window can.
func (s *Server) HandleHistoryTable(w http.ResponseWriter, r *http.Request) {
	sessions, comics, left, err := s.Store.History()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	date := func(t time.Time, layout string) string {
		if t.IsZero() || t.Unix() <= 0 {
			return ""
		}
		return t.In(time.Local).Format(layout)
	}
	count := func(n int) string {
		if n <= 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	minutes := func(seconds int) string {
		if seconds <= 0 {
			return ""
		}
		return strconv.Itoa(max(1, (seconds+30)/60))
	}
	times := [][]string{{"Date", "Time", "Series", "Issue", "Title", "Pages", "Minutes", "File"}}
	for _, h := range sessions {
		c := h.Comic
		times = append(times, []string{date(h.StartedAt, "2006-01-02"), date(h.StartedAt, "15:04"),
			c.Series, c.Number, c.Title, count(h.PagesRead), minutes(h.DurationS), c.File})
	}
	each := [][]string{{"Series", "Issue", "Title", "Read", "Last Read", "Times Opened", "Pages", "Minutes", "File"}}
	for _, c := range comics {
		read := ""
		switch {
		case c.Finished():
			read = "Yes"
		case c.Pages > 0:
			read = "Page " + strconv.Itoa(c.Page+1) + " of " + strconv.Itoa(c.Pages)
		}
		each = append(each, []string{c.Series, c.Number, c.Title, read, date(c.LastRead, "2006-01-02"),
			count(c.Opened), count(c.PagesRead), minutes(c.DurationS), c.File})
	}
	w.Header().Set("X-Left-Out", strconv.Itoa(left))
	sendXLSX(w, "Reading History.xlsx",
		sheet{"Reading", times, []int{12, 8, 32, 8, 32, 8, 10, 48}, []int{3, 5, 6}},
		sheet{"Comics", each, []int{32, 8, 32, 16, 12, 14, 8, 10, 48}, []int{1, 5, 6, 7}})
}

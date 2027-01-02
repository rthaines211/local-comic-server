package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func yearOf(t *testing.T, srv *Server, query string) store.YearSummary {
	t.Helper()
	w := httptest.NewRecorder()
	srv.HandleStatsYear(w, httptest.NewRequest("GET", "/stats/year"+query, nil))
	var out store.YearSummary
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
		t.Fatalf("%d %v %s", w.Code, err, w.Body)
	}
	return out
}

func inZone(t *testing.T, name string) {
	t.Helper()
	zone, err := time.LoadLocation(name)
	if err != nil {
		t.Skip(err)
	}
	was := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = was })
}

// 2,000 sessions in 2025, counted here in another way than the server does, with
// others right before and after that year by the local clock.
func TestYearOfTwoThousandSessions(t *testing.T) {
	inZone(t, "America/New_York")
	srv := newTestServer(t)
	writers := []string{"Ann Alpha", "Ben Beta, Ann Alpha", "Cy Gamma", "ann alpha"}
	for i, by := range writers {
		id := fmt.Sprint("s", i)
		if err := srv.Store.UpsertSeries(store.Series{ID: id, Name: fmt.Sprint("Series ", i), Writer: by, FolderPath: "/c/" + id}); err != nil {
			t.Fatal(err)
		}
		for _, g := range []string{"Crime", fmt.Sprint("Genre ", i)} {
			if _, err := srv.Store.DB().Exec(`INSERT INTO series_genres (series_id, genre) VALUES (?, ?)`, id, g); err != nil {
				t.Fatal(err)
			}
		}
	}
	tx, err := srv.Store.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	add := func(comic, series string, at time.Time, pages, seconds int) {
		t.Helper()
		if _, err := tx.Exec(`INSERT INTO reading_sessions (comic_id, series_id, started_at, ended_at, pages_read, duration_s) VALUES (?, ?, ?, ?, ?, ?)`,
			comic, series, at.UTC().Format("2006-01-02T15:04:05Z"), at.UTC().Format("2006-01-02T15:04:05Z"), pages, seconds); err != nil {
			t.Fatal(err)
		}
	}
	place := func(comic string, cur int, at time.Time) {
		t.Helper()
		if _, err := tx.Exec(`INSERT INTO reading_progress (comic_id, current_page, total_pages, read_at) VALUES (?, ?, 20, ?)`, comic, cur, at.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.Local)
	pages, seconds := 0, 0
	byDay, bySeries, byMonth := map[string]int{}, map[string]int{}, [12]int{}
	for i := range 2000 {
		// Every four hours or so from New Year, and none from day 334 on.
		at := start.Add(time.Duration(i) * 4 * time.Hour)
		n, d, series := 1+i*7%31, 60+i*13%900, fmt.Sprint("s", i%4)
		add(fmt.Sprint("c", i/2), series, at, n, d)
		pages, seconds = pages+n, seconds+d
		byDay[at.Format(time.DateOnly)] += n
		bySeries[series] += n
		byMonth[at.Month()-1] += n
	}
	for i := range 1000 {
		switch {
		case i < 700:
			place(fmt.Sprint("c", i), 20, start.AddDate(0, 3, 0))
		case i < 800: // not finished
			place(fmt.Sprint("c", i), 5, start.AddDate(0, 3, 0))
		case i < 900: // read again and finished the year after
			place(fmt.Sprint("c", i), 20, start.AddDate(1, 3, 0))
		}
	}
	place("marked", 20, start.AddDate(0, 3, 0)) // never read, only marked
	// Already 2025 in London, and still 2026 in New York after midnight UTC.
	add("before", "s0", start.Add(-time.Minute), 5000, 60)
	add("after", "s0", start.AddDate(1, 0, 0), 5000, 60)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	got := yearOf(t, srv, "?year=2025")
	if got.Sessions != 2000 || got.PagesRead != pages || got.TimeReadS != seconds || got.ComicsFinished != 700 || got.Months != byMonth {
		t.Errorf("got %+v, want %d pages, %d s", got, pages, seconds)
	}
	best := ""
	for day, n := range byDay {
		if best == "" || n > byDay[best] || n == byDay[best] && day < best {
			best = day
		}
	}
	if got.BusiestDay == nil || got.BusiestDay.Date != best || got.BusiestDay.Pages != byDay[best] {
		t.Errorf("busiest %+v, want %s with %d", got.BusiestDay, best, byDay[best])
	}
	// 2,000 times four hours is 333 days and 8 hours; an hour lost in March and
	// found again in November doesn't break the row.
	if got.DaysRead != len(byDay) || got.LongestStreak != len(byDay) {
		t.Errorf("%d days, %d in a row, want %d", got.DaysRead, got.LongestStreak, len(byDay))
	}
	if len(got.TopSeries) != 4 {
		t.Fatalf("top series %+v", got.TopSeries)
	}
	for i, s := range got.TopSeries {
		if s.Pages != bySeries[s.SeriesID] || i > 0 && s.Pages > got.TopSeries[i-1].Pages || s.CoverURL == "" {
			t.Errorf("top series %d: %+v, want %d pages", i, s, bySeries[s.SeriesID])
		}
	}
	if w := got.TopWriters[0]; w.Name != "Ann Alpha" || w.Pages != bySeries["s0"]+bySeries["s1"]+bySeries["s3"] || len(got.TopWriters) != 3 {
		t.Errorf("top writers %+v", got.TopWriters)
	}
	if g := got.TopGenres[0]; g.Name != "Crime" || g.Pages != pages || len(got.TopGenres) != 5 {
		t.Errorf("top genres %+v", got.TopGenres)
	}
	if fmt.Sprint(got.Years) != "[2026 2025 2024]" {
		t.Errorf("years %v", got.Years)
	}
	if none := yearOf(t, srv, "?year=2019"); none.PagesRead != 0 || none.BusiestDay != nil || none.TopSeries == nil || none.TopWriters == nil {
		t.Errorf("a year without reading: %+v", none)
	}
}

func TestYearThatIsNone(t *testing.T) {
	srv := newTestServer(t)
	for _, q := range []string{"?year=x", "?year=-1", "?year=99999"} {
		w := httptest.NewRecorder()
		srv.HandleStatsYear(w, httptest.NewRequest("GET", "/stats/year"+q, nil))
		if w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
	if got := yearOf(t, srv, ""); got.Year != time.Now().Year() {
		t.Errorf("without a year: %d", got.Year)
	}
}

// The year and the whole history are the same numbers when all of it is this year's.
func TestYearAgreesWithTheSummary(t *testing.T) {
	srv := newTestServer(t)
	seedSessionData(t, srv)
	w := httptest.NewRecorder()
	srv.HandleStatsSummary(w, httptest.NewRequest("GET", "/stats/summary", nil))
	var all StatsSummaryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil {
		t.Fatal(err)
	}
	pages, seconds := 0, 0
	for _, y := range yearOf(t, srv, "").Years { // two of them just after New Year
		got := yearOf(t, srv, fmt.Sprint("?year=", y))
		pages, seconds = pages+got.PagesRead, seconds+got.TimeReadS
	}
	if pages != all.AllTime.PagesRead || seconds != all.AllTime.TimeReadS {
		t.Errorf("years %d pages %d s, all time %+v", pages, seconds, all.AllTime)
	}
}

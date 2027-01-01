package store

import (
	"cmp"
	"database/sql"
	"maps"
	"slices"
	"strings"
	"time"
)

// YearSummary is one calendar year of reading, by this computer's clock. Its rules
// are those of SpinRack's own year page, so that the two agree.
type YearSummary struct {
	Year int `json:"year"`
	// ComicsFinished are the comics read to the end this year: last read in it, and
	// with a reading session in it. One that was only marked as read has none.
	ComicsFinished int `json:"comics_finished"`
	PagesRead      int `json:"pages_read"`
	TimeReadS      int `json:"time_read_s"`
	Sessions       int `json:"sessions"`
	DaysRead       int `json:"days_read"`
	// LongestStreak is the most days in a row, within the year.
	LongestStreak int `json:"longest_streak"`
	// BusiestDay is the day with the most pages; nil in a year without reading.
	BusiestDay *DayRead `json:"busiest_day,omitempty"`
	// Months are the pages of each month, January first.
	Months [12]int `json:"months"`
	// A series' details are for the whole series, so each of its writers and genres
	// gets all the pages read of it. Hidden series count in the numbers above and
	// aren't named here, and nor are those that left the library.
	TopSeries     []SeriesPages `json:"top_series"`
	TopWriters    []NamePages   `json:"top_writers"`
	TopPublishers []NamePages   `json:"top_publishers"`
	TopGenres     []NamePages   `json:"top_genres"`
	// Years are all the years with reading, the newest first.
	Years []int `json:"years"`
}

// DayRead is what was read on one day.
type DayRead struct {
	Date      string `json:"date"`
	Pages     int    `json:"pages"`
	TimeReadS int    `json:"time_read_s"`
}

// NamePages is a writer, publisher or genre with the pages read of it.
type NamePages struct {
	Name  string `json:"name"`
	Pages int    `json:"pages"`
}

const yearTop = 10

// YearSummary sums up the reading of one year.
func (s *Store) YearSummary(year int) (*YearSummary, error) {
	out := &YearSummary{Year: year, TopSeries: []SeriesPages{}, Years: []int{}}
	days := map[string]*DayRead{}
	series := map[string]*SeriesPages{}
	comics := map[string]bool{}
	if err := s.yearSessions(func(comic, seriesID string, began time.Time, pages, seconds int) {
		if y := began.Year(); len(out.Years) == 0 || out.Years[0] != y {
			out.Years = slices.Insert(out.Years, 0, y) // they come oldest first
		}
		if began.Year() != year {
			return
		}
		out.Sessions++
		out.PagesRead += pages
		out.TimeReadS += seconds
		out.Months[began.Month()-1] += pages
		comics[comic] = true
		date := began.Format(time.DateOnly)
		if days[date] == nil {
			days[date] = &DayRead{Date: date}
		}
		days[date].Pages += pages
		days[date].TimeReadS += seconds
		if series[seriesID] == nil {
			series[seriesID] = &SeriesPages{SeriesID: seriesID}
		}
		series[seriesID].Pages += pages
		series[seriesID].TimeReadS += seconds
	}); err != nil {
		return nil, err
	}
	out.DaysRead = len(days)
	out.BusiestDay, out.LongestStreak = busiestAndStreak(days)

	var err error
	if out.ComicsFinished, err = s.finishedIn(year, comics); err != nil {
		return nil, err
	}
	if err := s.yearNames(out, series); err != nil {
		return nil, err
	}
	return out, nil
}

// yearSessions calls f with every session, the oldest first. Which year one is in
// depends on this computer's clock, which SQL doesn't know.
func (s *Store) yearSessions(f func(comic, series string, began time.Time, pages, seconds int)) error {
	rows, err := s.db.Query(`SELECT comic_id, COALESCE(series_id, ''), started_at, pages_read, duration_s FROM reading_sessions ORDER BY started_at`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var comic, series string
		var began time.Time
		var pages, seconds int
		if err := rows.Scan(&comic, &series, &began, &pages, &seconds); err != nil {
			return err
		}
		f(comic, series, began.In(time.Local), pages, seconds)
	}
	return rows.Err()
}

func busiestAndStreak(days map[string]*DayRead) (busiest *DayRead, streak int) {
	run, before := 0, ""
	for _, date := range slices.Sorted(maps.Keys(days)) {
		if d := days[date]; busiest == nil || d.Pages > busiest.Pages {
			busiest = d
		}
		// As dates, not times: a day by the local clock can have 23 hours.
		t, _ := time.Parse(time.DateOnly, date)
		if t.AddDate(0, 0, -1).Format(time.DateOnly) == before {
			run++
		} else {
			run = 1
		}
		streak, before = max(streak, run), date
	}
	return busiest, streak
}

// finishedIn counts those of comics that are finished and were last read in year.
func (s *Store) finishedIn(year int, comics map[string]bool) (int, error) {
	rows, err := s.db.Query(`SELECT comic_id, ` + placeTime + ` FROM reading_progress WHERE total_pages > 0 AND current_page >= total_pages`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return 0, err
		}
		if comics[id] && time.UnixMilli(at).In(time.Local).Year() == year {
			n++
		}
	}
	return n, rows.Err()
}

// yearNames fills in the top lists.
func (s *Store) yearNames(out *YearSummary, read map[string]*SeriesPages) error {
	writers, publishers, genres := pageTally{}, pageTally{}, pageTally{}
	rows, err := s.db.Query(`SELECT s.id, s.name, COALESCE(s.writer, ''), COALESCE(` + shownPublisher + `, '')
		FROM series s LEFT JOIN series_enrichment se ON se.series_id = s.id WHERE s.id NOT IN ` + hiddenSeries)
	if err != nil {
		return err
	}
	defer rows.Close()
	shown := map[string]int{}
	for rows.Next() {
		var id, name, by, publisher string
		if err := rows.Scan(&id, &name, &by, &publisher); err != nil {
			return err
		}
		r := read[id]
		if r == nil {
			continue
		}
		shown[id] = r.Pages
		r.Name = name
		out.TopSeries = append(out.TopSeries, *r)
		writers.add(r.Pages, splitCreators(by)...)
		publishers.add(r.Pages, publisher)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.SortFunc(out.TopSeries, func(a, b SeriesPages) int {
		return cmp.Or(cmp.Compare(b.Pages, a.Pages), cmp.Compare(a.Name, b.Name), cmp.Compare(a.SeriesID, b.SeriesID))
	})
	out.TopSeries = out.TopSeries[:min(len(out.TopSeries), yearTop)]
	if err := eachGenre(s.db, func(series, genre string) {
		genres.add(shown[series], genre)
	}); err != nil {
		return err
	}
	out.TopWriters, out.TopPublishers, out.TopGenres = writers.top(), publishers.top(), genres.top()
	return nil
}

func eachGenre(db *sql.DB, f func(series, genre string)) error {
	rows, err := db.Query(`SELECT series_id, genre FROM series_genres ORDER BY series_id, genre`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var series, genre string
		if err := rows.Scan(&series, &genre); err != nil {
			return err
		}
		f(series, genre)
	}
	return rows.Err()
}

// pageTally adds up pages by name. "Horror" and "horror" are one.
type pageTally map[string]*NamePages

func (t pageTally) add(pages int, names ...string) {
	once := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		key := strings.ToLower(n)
		if n == "" || pages == 0 || once[key] {
			continue
		}
		once[key] = true
		if t[key] == nil {
			t[key] = &NamePages{Name: n}
		}
		t[key].Pages += pages
	}
}

func (t pageTally) top() []NamePages {
	out := make([]NamePages, 0, len(t))
	for _, n := range t {
		out = append(out, *n)
	}
	slices.SortFunc(out, func(a, b NamePages) int {
		return cmp.Or(cmp.Compare(b.Pages, a.Pages), cmp.Compare(a.Name, b.Name))
	})
	return out[:min(len(out), yearTop)]
}

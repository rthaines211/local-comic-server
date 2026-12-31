package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

type ReadingSession struct {
	ID        int       `json:"id"`
	ComicID   string    `json:"comic_id"`
	SeriesID  string    `json:"series_id"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	PagesRead int       `json:"pages_read"`
	DurationS int       `json:"duration_s"`
	CreatedAt time.Time `json:"created_at"`
}

type SessionStats struct {
	AllTimePagesRead int `json:"all_time_pages_read"`
	AllTimeTimeS     int `json:"all_time_time_s"`
	WeekPagesRead    int `json:"week_pages_read"`
	WeekTimeS        int `json:"week_time_s"`
	MonthPagesRead   int `json:"month_pages_read"`
	MonthTimeS       int `json:"month_time_s"`
}

type DailyPages struct {
	Date  string `json:"date"`
	Pages int    `json:"pages"`
}

type NameCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type SeriesPages struct {
	SeriesID  string `json:"series_id"`
	Name      string `json:"name"`
	Pages     int    `json:"pages"`
	TimeReadS int    `json:"time_read_s"`
	CoverURL  string `json:"cover_url"`
}

type HourPages struct {
	Hour  int `json:"hour"`
	Pages int `json:"pages"`
}

const sqliteDatetimeFmt = "2006-01-02T15:04:05Z"

// CreateSession stores a session, once: a device that didn't hear that it arrived
// sends it again. A comic is opened once at any one moment, so that tells it.
func (s *Store) CreateSession(sess ReadingSession) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	sess.ComicID = currentID(tx, movedComic, sess.ComicID)
	sess.SeriesID = currentID(tx, movedSeries, sess.SeriesID)
	var id int64
	// A few seconds either way, less than the shortest session: a start that was put
	// right for the device's wrong clock isn't the same to the second twice.
	err = tx.QueryRow(`SELECT id FROM reading_sessions WHERE comic_id = ? AND started_at BETWEEN ? AND ? AND duration_s = ? AND pages_read = ?`,
		sess.ComicID, sess.StartedAt.Add(-4*time.Second).UTC().Format(sqliteDatetimeFmt), sess.StartedAt.Add(4*time.Second).UTC().Format(sqliteDatetimeFmt),
		sess.DurationS, sess.PagesRead).Scan(&id)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	result, err := tx.Exec(`
		INSERT INTO reading_sessions (comic_id, series_id, started_at, ended_at, pages_read, duration_s)
		VALUES (?, ?, ?, ?, ?, ?)
	`, sess.ComicID, sess.SeriesID,
		sess.StartedAt.UTC().Format(sqliteDatetimeFmt),
		sess.EndedAt.UTC().Format(sqliteDatetimeFmt),
		sess.PagesRead, sess.DurationS)
	if err != nil {
		return 0, err
	}
	if id, err = result.LastInsertId(); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// dropRepeatedSessions takes out the ones that were stored more than once before
// CreateSession looked.
func dropRepeatedSessions(db *sql.DB) error {
	_, err := db.Exec(`DELETE FROM reading_sessions WHERE id NOT IN (
		SELECT MIN(id) FROM reading_sessions GROUP BY comic_id, started_at, duration_s, pages_read)`)
	return err
}

func (s *Store) ListSessions(page, limit int) ([]ReadingSession, int, error) {
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM reading_sessions WHERE COALESCE(series_id, '') NOT IN ` + hiddenSeries).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * limit
	rows, err := s.db.Query(`
		SELECT id, comic_id, COALESCE(series_id, ''), started_at, ended_at, pages_read, duration_s, created_at
		FROM reading_sessions
		WHERE COALESCE(series_id, '') NOT IN `+hiddenSeries+`
		ORDER BY started_at DESC
		LIMIT ? OFFSET ?
	`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var sessions []ReadingSession
	for rows.Next() {
		var sess ReadingSession
		if err := rows.Scan(&sess.ID, &sess.ComicID, &sess.SeriesID,
			&sess.StartedAt, &sess.EndedAt, &sess.PagesRead, &sess.DurationS, &sess.CreatedAt); err != nil {
			return nil, 0, err
		}
		sessions = append(sessions, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if sessions == nil {
		sessions = []ReadingSession{}
	}
	return sessions, total, nil
}

func (s *Store) SessionStats() (*SessionStats, error) {
	now := time.Now().UTC()
	week := now.AddDate(0, 0, -7).Format(sqliteDatetimeFmt)
	month := now.AddDate(0, 0, -30).Format(sqliteDatetimeFmt)

	var stats SessionStats
	err := s.db.QueryRow(`
		SELECT
			COALESCE(SUM(pages_read), 0),
			COALESCE(SUM(duration_s), 0),
			COALESCE(SUM(CASE WHEN started_at >= ? THEN pages_read ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN started_at >= ? THEN duration_s ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN started_at >= ? THEN pages_read ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN started_at >= ? THEN duration_s ELSE 0 END), 0)
		FROM reading_sessions
	`, week, week, month, month).Scan(
		&stats.AllTimePagesRead, &stats.AllTimeTimeS,
		&stats.WeekPagesRead, &stats.WeekTimeS,
		&stats.MonthPagesRead, &stats.MonthTimeS,
	)
	if err != nil {
		return nil, err
	}
	return &stats, nil
}

// eachSession calls f with when each session began, by this computer's clock,
// and its pages, the oldest one first. Days and hours are worked out from that
// here, not in SQL: its days are London's.
func (s *Store) eachSession(since time.Time, f func(began time.Time, pages int)) error {
	rows, err := s.db.Query(`SELECT started_at, pages_read FROM reading_sessions WHERE started_at >= ? ORDER BY started_at`,
		since.UTC().Format(sqliteDatetimeFmt))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var began time.Time
		var pages int
		if err := rows.Scan(&began, &pages); err != nil {
			return err
		}
		f(began.In(time.Local), pages)
	}
	return rows.Err()
}

// PagesPerDay gives the pages read on each of the last days, today last.
func (s *Store) PagesPerDay(days int) ([]DailyPages, error) {
	return s.pagesPerDay(days, time.Now())
}

func (s *Store) pagesPerDay(days int, now time.Time) ([]DailyPages, error) {
	// Noon, because a clock change can skip midnight.
	y, m, d := now.In(time.Local).Date()
	day := func(i int) time.Time { return time.Date(y, m, d-(days-1-i), 12, 0, 0, 0, time.Local) }
	pages := map[string]int{}
	err := s.eachSession(day(0).AddDate(0, 0, -1), func(began time.Time, n int) {
		pages[began.Format(time.DateOnly)] += n
	})
	if err != nil {
		return nil, err
	}
	result := make([]DailyPages, days)
	for i := range result {
		date := day(i).Format(time.DateOnly)
		result[i] = DailyPages{Date: date, Pages: pages[date]}
	}
	return result, nil
}

func (s *Store) TopSessionGenres(limit int) ([]NameCount, error) {
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT sg.genre, COUNT(*) AS cnt
		FROM reading_sessions rs
		JOIN series_genres sg ON rs.series_id = sg.series_id
		GROUP BY sg.genre
		ORDER BY cnt DESC
		LIMIT %d
	`, limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []NameCount
	for rows.Next() {
		var nc NameCount
		if err := rows.Scan(&nc.Name, &nc.Count); err != nil {
			return nil, err
		}
		results = append(results, nc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if results == nil {
		results = []NameCount{}
	}
	return results, nil
}

func (s *Store) TopSeriesByPages(limit int) ([]SeriesPages, error) {
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT rs.series_id,
		       COALESCE(ser.name, '') AS name,
		       SUM(rs.pages_read) AS pages,
		       SUM(rs.duration_s) AS time_s
		FROM reading_sessions rs
		LEFT JOIN series ser ON ser.id = rs.series_id
		WHERE rs.series_id != '' AND rs.series_id NOT IN `+hiddenSeries+`
		GROUP BY rs.series_id
		ORDER BY pages DESC
		LIMIT %d
	`, limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []SeriesPages
	for rows.Next() {
		var sp SeriesPages
		if err := rows.Scan(&sp.SeriesID, &sp.Name, &sp.Pages, &sp.TimeReadS); err != nil {
			return nil, err
		}
		results = append(results, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if results == nil {
		results = []SeriesPages{}
	}
	return results, nil
}

func (s *Store) AvgSessionDuration() (int, error) {
	var avg int
	err := s.db.QueryRow(`
		SELECT COALESCE(CAST(AVG(duration_s) AS INTEGER), 0)
		FROM reading_sessions
	`).Scan(&avg)
	if err != nil {
		return 0, err
	}
	return avg, nil
}

func (s *Store) SeriesStarted() (int, error) {
	var n int
	err := s.db.QueryRow(`
		SELECT COUNT(DISTINCT series_id)
		FROM reading_sessions
		WHERE series_id != ''
	`).Scan(&n)
	if err != nil {
		return 0, err
	}
	return n, nil
}

var comicVineIDSuffix = regexp.MustCompile(`\s*\[\d+\]\s*$`)

func splitCreators(raw string) []string {
	if raw == "" {
		return nil
	}
	var result []string
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		s = comicVineIDSuffix.ReplaceAllString(s, "")
		if s != "" {
			result = append(result, s)
		}
	}
	return result
}

func (s *Store) TopSessionPublishers(limit int) ([]NameCount, error) {
	rows, err := s.db.Query(`
		SELECT `+shownPublisher+` AS pub, COUNT(*) AS cnt
		FROM reading_sessions rs
		JOIN series s ON rs.series_id = s.id
		LEFT JOIN series_enrichment se ON se.series_id = s.id
		WHERE pub <> ''
		GROUP BY pub
		ORDER BY cnt DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []NameCount
	for rows.Next() {
		var nc NameCount
		if err := rows.Scan(&nc.Name, &nc.Count); err != nil {
			return nil, err
		}
		results = append(results, nc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if results == nil {
		results = []NameCount{}
	}
	return results, nil
}

// SessionDays lists the days with a session, oldest first, each as midnight UTC
// of its date: a day by the local clock can have 23 or 25 hours.
func (s *Store) SessionDays() ([]time.Time, error) {
	var days []time.Time
	err := s.eachSession(time.Time{}, func(began time.Time, _ int) {
		y, m, d := began.Date()
		day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		if len(days) == 0 || day.After(days[len(days)-1]) {
			days = append(days, day)
		}
	})
	return days, err
}

func (s *Store) HourHistogram() ([]HourPages, error) {
	result := make([]HourPages, 24)
	for h := range result {
		result[h].Hour = h
	}
	err := s.eachSession(time.Time{}, func(began time.Time, pages int) {
		result[began.Hour()].Pages += pages
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Store) TopSessionWriters(limit int) ([]NameCount, error) {
	rows, err := s.db.Query(`
		SELECT COALESCE(ser.writer, '') AS writer
		FROM reading_sessions rs
		JOIN series ser ON rs.series_id = ser.id
		WHERE ser.writer IS NOT NULL AND ser.writer != ''
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		for _, w := range splitCreators(raw) {
			counts[w]++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	results := make([]NameCount, 0, len(counts))
	for name, count := range counts {
		results = append(results, NameCount{Name: name, Count: count})
	}
	// Sort: count desc, then name asc for stable ordering on ties.
	sort.Slice(results, func(i, j int) bool {
		if results[i].Count != results[j].Count {
			return results[i].Count > results[j].Count
		}
		return results[i].Name < results[j].Name
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

// SeriesTotalDurationS returns the sum of duration_s across all reading_sessions
// rows where series_id = ?. Returns 0 if no sessions.
func (s *Store) SeriesTotalDurationS(seriesID string) (int, error) {
	var total int
	err := s.db.QueryRow(
		`SELECT COALESCE(SUM(duration_s), 0) FROM reading_sessions WHERE series_id = ?`,
		seriesID,
	).Scan(&total)
	return total, err
}

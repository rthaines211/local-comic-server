package store

import "time"

// DeviceReading is the comic a device read last and how far it got.
type DeviceReading struct {
	DeviceID, ComicID string
	Page              int // counted from 0; Total once the comic is finished
	Total             int
	At                time.Time
}

// NoteDeviceReading keeps what a device just read. An older note never takes
// the place of a newer one. A comic that arrives finished counts only when the
// device was reading it: marking one as read looks the same.
func (s *Store) NoteDeviceReading(d DeviceReading) error {
	_, err := s.db.Exec(`INSERT INTO device_reading (device_id, comic_id, page, total, read_at)
		SELECT ?1, ?2, ?3, ?4, ?5
		WHERE ?3 < ?4 OR EXISTS (SELECT 1 FROM device_reading WHERE device_id = ?1 AND comic_id = ?2)
		ON CONFLICT(device_id) DO UPDATE SET
			comic_id = excluded.comic_id, page = excluded.page,
			total = excluded.total, read_at = excluded.read_at
		WHERE excluded.read_at >= device_reading.read_at`,
		d.DeviceID, d.ComicID, d.Page, d.Total, d.At.UnixMilli())
	return err
}

// ListDeviceReading returns what each device read last, the latest first.
func (s *Store) ListDeviceReading() ([]DeviceReading, error) {
	rows, err := s.db.Query(`SELECT device_id, comic_id, page, total, read_at FROM device_reading ORDER BY read_at DESC, device_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeviceReading
	for rows.Next() {
		var d DeviceReading
		var at int64
		if err := rows.Scan(&d.DeviceID, &d.ComicID, &d.Page, &d.Total, &at); err != nil {
			return nil, err
		}
		d.At = time.UnixMilli(at)
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetIssue returns one comic by its id, ErrNotFound when it isn't listed.
func (s *Store) GetIssue(id string) (*Issue, error) {
	sid, err := s.SeriesIDForComic(id)
	if err != nil {
		return nil, err
	}
	issues, err := s.ListIssues(sid)
	if err != nil {
		return nil, err
	}
	for _, i := range issues {
		if i.ID == id {
			return &i, nil
		}
	}
	return nil, ErrNotFound
}

// PagesByDay is how many pages were read on each of the last n days, today
// last, by the clock of now's own time zone.
func (s *Store) PagesByDay(now time.Time, n int) ([]DailyPages, error) {
	start := time.Date(now.Year(), now.Month(), now.Day()-(n-1), 0, 0, 0, 0, now.Location())
	out := make([]DailyPages, n)
	at := map[string]int{}
	for i := range out {
		out[i].Date = start.AddDate(0, 0, i).Format("2006-01-02")
		at[out[i].Date] = i
	}
	rows, err := s.db.Query(`SELECT started_at, pages_read FROM reading_sessions WHERE started_at >= ?`,
		start.UTC().Format(sqliteDatetimeFmt))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t time.Time
		var pages int
		if err := rows.Scan(&t, &pages); err != nil {
			return nil, err
		}
		if i, ok := at[t.In(now.Location()).Format("2006-01-02")]; ok {
			out[i].Pages += pages
		}
	}
	return out, rows.Err()
}

package store

// LCS notes when it first saw a series (series.created_at) and a comic
// (issues.added_at), for what shows as just added. A library's first scan finds
// all of it at once, and nothing in there is news: its series go by the age of
// their files instead, and its comics have no date.

const startTracking = `INSERT OR IGNORE INTO migrations (name, done_at) SELECT 'first_scan', CAST(strftime('%s', 'now') AS INTEGER)`

// Tracking reports whether what a scan finds from now on is new: the library
// had its first scan.
func (s *Store) Tracking() (yes bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM migrations WHERE name = 'first_scan')`).Scan(&yes)
	return yes, err
}

// StartTracking says that the first scan is done. Without a series it wasn't:
// the folder was empty, or its comics were still on their way.
func (s *Store) StartTracking() error {
	_, err := s.db.Exec(startTracking + ` WHERE EXISTS (SELECT 1 FROM series)`)
	return err
}

// Arrived is a comic that a scan found after the library's first.
type Arrived struct {
	ComicID, SeriesID string
	At                int64 // issues.added_at
}

// ListArrived lists the comics that came after since, a moment that LastArrival
// or an earlier list gave, oldest first. Those of hidden series aren't among them.
func (s *Store) ListArrived(since int64) (out []Arrived, err error) {
	hidden, err := s.HiddenSeriesIDs()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id, series_id, added_at FROM issues WHERE added_at > ? ORDER BY added_at, series_id, position`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Arrived
		if err := rows.Scan(&a.ComicID, &a.SeriesID, &a.At); err != nil {
			return nil, err
		}
		if !hidden[a.SeriesID] {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

// LastArrival is when the newest comic came, 0 when none did.
func (s *Store) LastArrival() (at int64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(MAX(added_at), 0) FROM issues`).Scan(&at)
	return at, err
}

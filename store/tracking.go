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

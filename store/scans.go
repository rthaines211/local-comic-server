package store

import (
	"database/sql"
	"time"
)

// SetLastScan notes when a scan went from start to end.
func (s *Store) SetLastScan(at time.Time) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO last_scan (one, at) VALUES (1, ?)`, at.UnixMilli())
	return err
}

// ForgetLastScan makes the next scan due now.
func (s *Store) ForgetLastScan() error {
	_, err := s.db.Exec(`DELETE FROM last_scan`)
	return err
}

// LastScan is when the last such scan ended; zero when none did.
func (s *Store) LastScan() (time.Time, error) {
	var ms int64
	err := s.db.QueryRow(`SELECT at FROM last_scan`).Scan(&ms)
	if err == sql.ErrNoRows {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(ms), nil
}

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

// CameBack notes that this library file took the place of a newer one: the next
// scan is due now, and devices get everything again.
func (s *Store) CameBack(at time.Time) error {
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO restored (one, at) VALUES (1, ?)`, at.UnixMilli()); err != nil {
		return err
	}
	return s.ForgetLastScan()
}

// CameBackAt is when that was; zero for never.
func (s *Store) CameBackAt() (time.Time, error) {
	var ms int64
	err := s.db.QueryRow(`SELECT at FROM restored`).Scan(&ms)
	if err == sql.ErrNoRows {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(ms), nil
}

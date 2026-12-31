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
// scan is due now, and devices get everything again. With itsPlaces the copy's
// reading places are the ones to keep, so no device is asked for its newer ones.
func (s *Store) CameBack(at time.Time, itsPlaces bool) error {
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO restored (one, at, places) VALUES (1, ?, ?)`, at.UnixMilli(), itsPlaces); err != nil {
		return err
	}
	return s.ForgetLastScan()
}

// CameBackAt is when that was; zero for never.
func (s *Store) CameBackAt() (at time.Time, itsPlaces bool, err error) {
	var ms int64
	err = s.db.QueryRow(`SELECT at, places FROM restored`).Scan(&ms, &itsPlaces)
	if err == sql.ErrNoRows {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return time.UnixMilli(ms), itsPlaces, nil
}

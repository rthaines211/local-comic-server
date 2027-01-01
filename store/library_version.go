package store

import "fmt"

// LibraryVersion is another one whenever what readers get of the library changed,
// and newest is when that last was, in seconds. Two changes in one second can have
// the same version.
func (s *Store) LibraryVersion() (version string, newest int64, err error) {
	var series int64
	err = s.db.QueryRow(`SELECT COUNT(*), COALESCE(CAST(strftime('%s', MAX(updated_at)) AS INTEGER), 0) FROM series`).Scan(&series, &newest)
	return fmt.Sprintf("%d-%d", newest, series), newest, err
}

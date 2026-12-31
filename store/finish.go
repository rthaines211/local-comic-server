package store

import (
	"database/sql"
	"errors"
	"os"
	"time"
)

// ErrStillInUse is Finish running out of time.
var ErrStillInUse = errors.New("the library was still being used")

// Finish closes the library and waits for what is being saved right now. The
// last one to leave has SQLite move everything into the one file, so that a copy
// of only that file is the whole library. Out of time, nothing saved is lost: it
// is in the -wal file, and the next start reads it.
func (s *Store) Finish(within time.Duration) error {
	done := make(chan error, 1)
	go func() {
		err := s.db.Close()
		for s.db.Stats().OpenConnections > 0 { // each is closed when its work is done
			time.Sleep(2 * time.Millisecond)
		}
		if err == nil {
			err = intoOneFile(s.path)
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(within):
		return ErrStillInUse
	}
}

// intoOneFile moves what is left in the -wal file into the library. Closing does
// that by itself, except when two connections close at the same moment: then each
// leaves it to the other.
func intoOneFile(path string) error {
	if fi, err := os.Stat(path + "-wal"); err != nil || fi.Size() == 0 {
		return nil
	}
	db, err := sql.Open(libraryDriver, fileURI(path)+"?mode=rw&_busy_timeout=1000")
	if err != nil {
		return err
	}
	defer db.Close()
	var busy, pages, moved int
	if err := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &moved); err != nil {
		return err
	}
	if busy != 0 {
		return ErrStillInUse
	}
	return nil
}

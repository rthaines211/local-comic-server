package store

import (
	"errors"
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
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(within):
		return ErrStillInUse
	}
}

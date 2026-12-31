package store

import (
	"path/filepath"
	"testing"
)

// A device can sync in the very millisecond LCS starts. It isn't from a library
// that is gone.
func TestSyncInTheMillisecondOfTheStart(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "lcs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.Exec(`UPDATE sync_clock SET at = 1000`); err != nil {
		t.Fatal(err)
	}
	if err := noteStart(s.db, 5000); err != nil {
		t.Fatal(err)
	}
	for since, want := range map[int64]bool{1000: false, 1001: true, 4999: true, 5000: false, 5001: false} {
		if back, err := s.WentBack(since, 6000); err != nil || back != want {
			t.Errorf("a time of %d: went back %v, want %v (%v)", since, back, want, err)
		}
	}
}

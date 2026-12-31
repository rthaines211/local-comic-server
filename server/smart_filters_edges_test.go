package server

import (
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func TestReadingStateAtItsEdges(t *testing.T) {
	for _, c := range []struct {
		issues, read int
		started      bool
		want         string
	}{
		{0, 0, false, "unread"},      // a folder whose comics are gone
		{0, 0, true, "in_progress"},  // nothing to finish
		{0, 2, false, "in_progress"}, // read, and gone since
		{1, 0, false, "unread"},
		{1, 0, true, "in_progress"}, // page 2 of the only comic
		{1, 1, false, "completed"},
		{12, 1, false, "in_progress"},
		{12, 11, true, "in_progress"},
		{12, 12, false, "completed"},
		{12, 12, true, "completed"},  // reading one again
		{12, 13, false, "completed"}, // a read annual counted along
	} {
		if got := computeStatus(c.issues, c.read, c.started); got != c.want {
			t.Errorf("%d issues, %d read, started %v: %s, want %s", c.issues, c.read, c.started, got, c.want)
		}
	}
}

func TestDateAddedAtItsEdges(t *testing.T) {
	const day = 24 * time.Hour
	for _, c := range []struct {
		name  string
		ago   time.Duration
		value string
		want  bool
	}{
		{"just now", 0, "1", true},
		{"a minute inside", 7*day - time.Minute, "7", true},
		{"a minute outside", 7*day + time.Minute, "7", false},
		{"the clock was ahead", -time.Hour, "7", true},
		{"no days", time.Minute, "0", false},
		{"fewer than none", time.Minute, "-3", false},
		{"typed with a space", time.Hour, " 7 ", true},
		{"half a day", time.Hour, "0.5", false},
		{"no number", time.Hour, "week", false},
		{"nothing typed", time.Hour, "", false},
		// Longer than Go's longest Duration: once this listed nothing.
		{"as good as always", 3000 * day, "200000", true},
	} {
		s := store.Series{CreatedAt: time.Now().Add(-c.ago)}
		if got := matchDateAdded(s, "within_days", c.value); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	for _, unknown := range []time.Time{{}, time.Unix(0, 0)} {
		if matchDateAdded(store.Series{CreatedAt: unknown}, "within_days", "200000") {
			t.Errorf("%v counts as known", unknown)
		}
	}
	if matchDateAdded(store.Series{CreatedAt: time.Now()}, "eq", "7") {
		t.Error("an unknown rule matched")
	}
}

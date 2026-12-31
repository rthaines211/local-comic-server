package server

import (
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// arrivals says when what a scan finds came into the library.
type arrivals struct {
	// at is one moment for the whole scan, so that what came together stays
	// together. Zero in a library's first scan, where nothing is new.
	at time.Time
}

func newArrivals(st *store.Store) (arrivals, error) {
	tracking, err := st.Tracking()
	if err != nil || !tracking {
		return arrivals{}, err
	}
	return arrivals{at: time.Now().Truncate(time.Second)}, nil
}

// series is when a new series came: now, however old its files are. In the
// first scan their age is the best there is to put a whole library in order.
func (a arrivals) series(e seriesEntry) time.Time {
	if !a.at.IsZero() {
		return a.at
	}
	t := oldestMtime(e)
	if now := time.Now(); t.After(now) { // a wrong clock: it would stay first for years
		return now
	}
	return t
}

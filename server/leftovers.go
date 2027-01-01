package server

import (
	"time"

	"github.com/rthaines211/gutter-server/writeback"
)

// KeepSwept clears away, a few minutes after the start and then once a day, what
// LCS left half-written when it was stopped. It does so also when writing into
// comics is off: an older LCS always wrote.
func KeepSwept(s *Server, roots func() []string, scanning func() bool) {
	go func() {
		defer caught("leftovers", nil)
		time.Sleep(5 * time.Minute)
		for {
			for scanning() || s.quiet() {
				time.Sleep(time.Minute)
			}
			var p pace
			writeback.SweepLeftovers(s.Store, roots(), func() bool {
				p.next()
				return !scanning() // it goes on tomorrow
			})
			time.Sleep(24 * time.Hour)
		}
	}()
}

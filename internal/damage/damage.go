// Package damage breaks files for tests.
package damage

import (
	"bytes"
	"math/rand/v2"
	"slices"
)

// Do gives back data with something wrong with it; other is another file to
// take a piece from, or nil.
func Do(r *rand.Rand, data, other []byte) []byte {
	d := bytes.Clone(data)
	for range 1 + r.IntN(3) {
		if len(d) == 0 {
			return d
		}
		at := r.IntN(len(d))
		if r.IntN(3) == 0 { // the start and the end say how the rest is read
			at = r.IntN(min(len(d), 128))
			if r.IntN(2) == 0 {
				at = len(d) - 1 - at
			}
		}
		n := min(len(d)-at, 1+r.IntN(64))
		switch r.IntN(8) {
		case 0: // cut off
			d = d[:at]
		case 1: // a hole
			clear(d[at : at+n])
		case 2: // the largest number there is
			for i := range min(n, 8) {
				d[at+i] = 0xff
			}
		case 3:
			for i := range n {
				d[at+i] = byte(r.Uint32())
			}
		case 4:
			d[at] ^= 1 << r.IntN(8)
		case 5: // a piece twice
			d = slices.Insert(d, at, bytes.Clone(d[at:at+n])...)
		case 6: // a piece gone
			d = slices.Delete(d, at, at+n)
		case 7: // the end of another file
			if len(other) > 0 {
				d = append(d[:at], other[r.IntN(len(other)):]...)
			}
		}
	}
	return d
}

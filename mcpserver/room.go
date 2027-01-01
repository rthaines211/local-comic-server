package mcpserver

import "encoding/json"

// maxAnswer is the most text one answer holds, in bytes: some 12,000 tokens. More
// would crowd the talk itself out. sizes_test.go measures every tool on a large
// library.
const maxAnswer = 48_000

// room is what is left of an answer for its lists.
type room int

// newRoom leaves some for the rest of the answer.
func newRoom() room { return maxAnswer - 4_000 }

// fits takes v's size off, or reports that there's no place for it.
func (r *room) fits(v any) bool {
	b, err := json.Marshal(v)
	if err != nil || len(b)+1 > int(*r) {
		return false
	}
	*r -= room(len(b) + 1)
	return true
}

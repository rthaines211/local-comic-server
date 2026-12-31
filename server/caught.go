package server

import (
	"log"
	"runtime/debug"
)

// caught keeps the server going when reading a comic trips the code that reads
// it. Defer it in every goroutine that opens comics, where a panic would end the
// program; then is what to do instead, and may be nil.
func caught(what string, then func()) {
	p := recover()
	if p == nil {
		return
	}
	log.Printf("%s: %v\n%s", what, p, debug.Stack())
	if then != nil {
		then()
	}
}

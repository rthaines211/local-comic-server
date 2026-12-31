package archive

import (
	"fmt"
	"log"
	"runtime/debug"
)

// caught turns a panic into an error: a damaged comic that trips the code that
// reads it is a comic that can't be read, and not the end of the server.
func caught(path string, err *error) {
	if p := recover(); p != nil {
		log.Printf("reading %s: %v\n%s", path, p, debug.Stack())
		*err = fmt.Errorf("%w: %v", errTripped, p)
	}
}

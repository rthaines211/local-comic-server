package server

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// readsAtOnce is how many comics a scan reads side by side. Most of a scan is
// waiting for the disk or the network.
const readsAtOnce = 6

// readAhead reads the comics a loop is about to ask for, a few side by side, and
// hands the results over in the loop's order. The loop decides and writes as if
// it had read each itself, so nothing else has to know. While someone reads it
// gives way to them (give_way.go). Only the goroutine of
// the loop may use it.
type readAhead[T any] struct {
	// plan returns what to read for turn i of the loop, or nil. It is a guess:
	// the loop checks that what it gets is what it wants.
	plan    func(i int) func() T
	turns   int
	atOnce  int // 0: nothing is read ahead
	next    int // the first turn not planned yet
	reading map[int]chan T
	took    atomic.Int64 // how long the last one read took, in ns
}

func newReadAhead[T any](turns, atOnce int, plan func(i int) func() T) *readAhead[T] {
	if scanFileDelay > 0 {
		atOnce = 0 // the user wants a scan to go easy on the disk
	}
	return &readAhead[T]{plan: plan, turns: turns, atOnce: atOnce, reading: map[int]chan T{}}
}

// take returns what was read for turn i, and waits for it. ok is false when
// nothing was. The turns before i are over.
func (a *readAhead[T]) take(i int) (result T, ok bool) {
	for turn := range a.reading {
		if turn < i {
			delete(a.reading, turn)
		}
	}
	a.next = max(a.next, i)
	a.fill()
	ch, ok := a.reading[i]
	if !ok {
		return result, false
	}
	result = <-ch
	delete(a.reading, i)
	a.fill()
	return result, true
}

func (a *readAhead[T]) fill() {
	for ; a.next < a.turns; a.next++ {
		if n := len(a.reading); n >= a.atOnce || n > 0 && someoneReads() {
			return
		}
		read := a.plan(a.next)
		if read == nil {
			continue
		}
		ch := make(chan T, 1) // never waits for a loop that ended
		a.reading[a.next] = ch
		go func() {
			giveWay(time.Duration(a.took.Load()))
			start := time.Now()
			result := read()
			a.took.Store(int64(time.Since(start)))
			ch <- result
		}()
	}
}

// Unpacking a large RAR or 7z can take a few hundred MB of memory, so those are
// read one at a time.
const largeComic = 100 << 20

var largeSlot = make(chan struct{}, 1)

// takeTurn waits until the comic at path may be read beside others. Call done
// after.
func takeTurn(path string) (done func()) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cbr", ".cb7", ".rar":
		if fi, err := os.Stat(path); err == nil && fi.Size() >= largeComic {
			largeSlot <- struct{}{}
			return func() { <-largeSlot }
		}
	}
	return func() {}
}

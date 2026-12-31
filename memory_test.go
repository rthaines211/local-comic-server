package main

import "testing"

func TestMemoryGoesBackOnceWorkIsOver(t *testing.T) {
	const mb = 1 << 20
	held, frees := uint64(50*mb), 0
	k := memoryKeeper{held: func() uint64 { return held }}
	k.free = func() { frees++; held = 60 * mb }
	for _, s := range []struct {
		held  uint64
		frees int
	}{
		{50 * mb, 0},
		{2000 * mb, 0}, // busy
		{3000 * mb, 0},
		{3000 * mb, 1}, // done
		{60 * mb, 1},   // nothing to gain
		{100 * mb, 1},
		{100 * mb, 1},
		{200 * mb, 1},
		{200 * mb, 2},
	} {
		held = s.held
		k.look()
		if frees != s.frees {
			t.Fatalf("at %d MB: freed %d times, want %d", s.held/mb, frees, s.frees)
		}
	}
	// What is in use can't be given back: it isn't tried over and over.
	held, frees = 900*mb, 0
	k.free = func() { frees++ }
	for range 10 {
		k.look()
	}
	if frees != 1 {
		t.Errorf("freed %d times", frees)
	}
	if n := heldMemory(); n == 0 || n > 1<<40 {
		t.Errorf("holding %d", n)
	}
}

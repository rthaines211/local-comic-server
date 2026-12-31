package main

import (
	"log"
	"math"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"time"
)

// memoryLimit is about how much memory the server may hold before it clears up
// after itself at once instead of when it suits. The largest picture and what
// goes on beside it fit in it. It isn't a wall: what is in use stays.
const memoryLimit = 1 << 30

// limitMemory sets the limit, lower in a container that has less. GOMEMLIMIT
// goes before it.
func limitMemory() {
	if os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	limit := int64(memoryLimit)
	if b, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
			limit = min(limit, n/4*3)
		}
	}
	debug.SetMemoryLimit(limit)
}

const (
	// memoryLook is how often to look, and spareMemory how much may be kept that
	// isn't needed: getting it back costs a moment.
	memoryLook  = 10 * time.Second
	spareMemory = 64 << 20
)

// giveMemoryBack returns memory to the system once heavy work is over. By itself
// Go lets go of it slowly, and of the last of it only when more work comes: a
// server that made covers for a minute would hold gigabytes for the rest of the
// day.
func giveMemoryBack() {
	k := memoryKeeper{held: heldMemory, free: debug.FreeOSMemory}
	for range time.Tick(memoryLook) {
		k.look()
	}
}

type memoryKeeper struct {
	held func() uint64
	free func()
	last uint64 // held at the last look
	kept uint64 // what was still held after freeing: in use
}

// look frees when nothing much was added since the last look, and there is more
// than there was after freeing the last time.
func (k *memoryKeeper) look() {
	now := k.held()
	quiet := now <= k.last+spareMemory/4
	k.last = now
	k.kept = min(k.kept, now)
	if !quiet || now < k.kept+spareMemory {
		return
	}
	k.free()
	k.last = k.held()
	k.kept = k.last
	if now > k.last+4*spareMemory {
		log.Printf("memory: gave back %d MB, holding %d MB", (now-k.last)>>20, k.last>>20)
	}
}

// heldMemory is what Go has from the system now.
func heldMemory() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 || s[1].Value.Kind() != metrics.KindUint64 {
		return math.MaxUint64
	}
	return s[0].Value.Uint64() - s[1].Value.Uint64()
}

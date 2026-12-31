package server

import (
	"fmt"
	"hash/maphash"
	"log"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// guessGuard slows down password guessing. After freeGuesses wrong passwords a
// device has to wait before the next one is looked at, and longer after each
// one that follows. Other devices don't notice.
//
// Only different passwords count: an iPad that still has the old password
// sends it with every cover it asks for.
type guessGuard struct {
	mu      sync.Mutex
	seed    maphash.Seed
	now     func() time.Time
	devices map[string]*guesses
	known   map[uint64]bool // devices that had the password right, see clientTag

	// note, if set, is told of wrong passwords, and whether it is another one than
	// that address tried before. It must not wait.
	note func(r *http.Request, addr string, another bool, at time.Time)
}

type guesses struct {
	wrong int
	tried []uint64 // hashes of the newest wrong ones
	last  time.Time
	noted time.Time // note was last told of a wrong one it knew
	until time.Time // nothing new is looked at before
}

const (
	freeGuesses   = 10
	firstWait     = 30 * time.Second
	longestWait   = 15 * time.Minute
	forgetGuesses = time.Hour // without a wrong one
	maxDevices    = 10000     // that are remembered
	keptGuesses   = 64
)

func newGuessGuard() *guessGuard {
	return &guessGuard{seed: maphash.MakeSeed(), now: time.Now,
		devices: map[string]*guesses{}, known: map[uint64]bool{}}
}

// check takes a password a request came with, and whether it is right. It
// returns whether to let the request in, or else how long the device has to
// wait (0: the password was wrong). guest says that it is the guest password.
func (g *guessGuard) check(r *http.Request, secret string, right, guest bool) (ok bool, wait time.Duration) {
	if g == nil { // a Server made by hand
		return right, 0
	}
	addr := clientAddr(r)
	tag, tagged := g.clientTag(r, addr, guest)
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	d := g.devices[addr]
	var before []uint64 // tried too long ago to wait for
	if d != nil && now.Sub(d.last) > forgetGuesses {
		delete(g.devices, addr)
		before = d.tried
		d = nil
	}
	waiting := d != nil && now.Before(d.until)
	if right {
		// While a device waits, the right password is refused too, or guessing
		// would go on at full speed. A device that signed in before is let in:
		// it can share its address with the one that guesses.
		if waiting && !(tagged && g.known[tag]) {
			return false, d.until.Sub(now)
		}
		if tagged && !g.known[tag] {
			if len(g.known) >= maxDevices {
				clear(g.known)
			}
			g.known[tag] = true
		}
		return true, 0
	}

	h := maphash.String(g.seed, secret)
	if d != nil {
		for _, t := range d.tried {
			if t == h {
				if now.Sub(d.noted) >= time.Minute {
					d.noted = now
					g.tell(r, addr, false, now)
				}
				return false, 0 // known to be wrong: says nothing new
			}
		}
	}
	if waiting {
		return false, d.until.Sub(now)
	}
	if d == nil {
		g.makeRoom(now)
		d = &guesses{}
		g.devices[addr] = d
	}
	d.wrong++
	d.last, d.noted = now, now
	g.tell(r, addr, !slices.Contains(before, h), now)
	if d.tried = append(d.tried, h); len(d.tried) > keptGuesses {
		d.tried = d.tried[1:]
	}
	if over := d.wrong - freeGuesses; over >= 0 {
		pause := longestWait
		if over < 5 { // 30 s, 1, 2, 4 and 8 minutes
			pause = firstWait << over
		}
		d.until = now.Add(pause)
		log.Printf("auth: %d wrong passwords from %s, it has to wait %v", d.wrong, addr, pause)
	}
	return false, 0
}

func (g *guessGuard) tell(r *http.Request, addr string, another bool, at time.Time) {
	if g.note != nil {
		g.note(r, addr, another, at)
	}
}

// makeRoom keeps the list from growing without end. Caller holds g.mu.
func (g *guessGuard) makeRoom(now time.Time) {
	if len(g.devices) < maxDevices {
		return
	}
	for a, d := range g.devices {
		if now.Sub(d.last) > forgetGuesses {
			delete(g.devices, a)
		}
	}
	for a, d := range g.devices {
		if len(g.devices) < maxDevices {
			return
		}
		if !now.Before(d.until) { // rather one that isn't waiting
			delete(g.devices, a)
		}
	}
	for a := range g.devices {
		if len(g.devices) < maxDevices {
			return
		}
		delete(g.devices, a)
	}
}

// clientAddr is the address of the device. A proxy on this computer (Tailscale
// Serve, Caddy) gives it in the last X-Forwarded-For entry. From anywhere else
// that header is only what the sender says, so it isn't used.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if hops := r.Header.Values("X-Forwarded-For"); len(hops) > 0 {
			all := strings.Split(hops[len(hops)-1], ",")
			if from := net.ParseIP(strings.TrimSpace(all[len(all)-1])); from != nil {
				return from.String()
			}
		}
	}
	return host
}

// clientTag stands for a device that says which one it is, as SpinRack does. One
// that signed in as a guest isn't known for the full password: it could guess
// that at full speed.
func (g *guessGuard) clientTag(r *http.Request, addr string, guest bool) (uint64, bool) {
	id := r.Header.Get("X-Device-ID")
	if id == "" {
		return 0, false
	}
	if guest {
		id = "guest\x00" + id
	}
	return maphash.String(g.seed, addr+"\x00"+id), true
}

// tooMany starts a 429 answer and returns what to tell the user.
func tooMany(w http.ResponseWriter, wait time.Duration) string {
	s := max(1, int(math.Ceil(wait.Seconds())))
	w.Header().Set("Retry-After", strconv.Itoa(s))
	in := fmt.Sprintf("%d seconds", s)
	if s > 90 {
		in = fmt.Sprintf("%d minutes", (s+59)/60)
	} else if s == 1 {
		in = "a second"
	}
	return "Too many wrong passwords from this device. Try again in " + in + "."
}

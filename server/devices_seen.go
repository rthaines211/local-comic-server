package server

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// recordDevice notes which client made each request. It wraps the mux inside
// RequireAuth, so only authenticated requests are recorded. The visitors of a
// look only library are strangers, and nothing about them is kept.
func (s *Server) recordDevice(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// kosyncPublic routes and /connect pass RequireAuth without credentials.
		if s.Store != nil && !s.LookOnly && r.Method != http.MethodOptions && r.URL.Path != "/healthz" && r.URL.Path != connectPath && !kosyncPublic(r) {
			s.touchSeen(r)
		}
		next.ServeHTTP(w, r)
	})
}

// seenID is which device a request is from: what it says itself, else "ua:" and
// what its program and address make.
func seenID(r *http.Request) string {
	if id := r.Header.Get("X-Device-ID"); id != "" {
		return id[:min(len(id), 128)]
	}
	ua := r.UserAgent()
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	sum := sha256.Sum256([]byte(ua[:min(len(ua), 128)] + " " + host))
	return "ua:" + hex.EncodeToString(sum[:])[:16]
}

func (s *Server) touchSeen(r *http.Request) {
	clip := func(s string) string { return s[:min(len(s), 128)] }
	ua := clip(r.UserAgent())
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	id := seenID(r)
	name := clip(r.Header.Get("X-Device-Name"))
	if name == "" {
		name = ua
	}
	now := time.Now()
	// ponytail: per-process throttle; a restart just writes once more
	if last, ok := s.seenWrites.Load(id); ok && now.Sub(last.(time.Time)) < time.Minute {
		return
	}
	s.seenWrites.Store(id, now)
	d := store.SeenDevice{ID: id, Name: name, UserAgent: ua, IP: host, FirstSeen: now, LastSeen: now}
	addr, key := clientAddr(r), deviceKey(r)
	outside, called := fromOutside(r), deviceName(r)
	s.aside(func() {
		_ = s.Store.TouchDevice(d)
		if outside != "" {
			if err := s.Store.NoteOutside(outside, called, now); err != nil {
				log.Printf("auth: noting a visit from %s: %v", outside, err)
			}
		}
		if !s.AuthOff {
			_ = s.Store.NoteRightPassword(addr, key, now)
		}
	})
}

// aside runs a device write that no request waits for.
func (s *Server) aside(write func()) {
	if s.deviceGo != nil {
		s.deviceGo(write)
		return
	}
	seenGo(write)
}

// seenGo runs a device write off the request. A var so the tests can run it
// inline: one that outlives its test writes into the folder being deleted.
var seenGo = func(f func()) { go f() }

// HandleSeenDevices lists clients seen recently, newest first. One with a key of
// its own has key_id, to remove it by; the others use the password.
func (s *Server) HandleSeenDevices(w http.ResponseWriter, r *http.Request) {
	ds, err := s.Store.ListSeenDevices()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type device struct {
		store.SeenDevice
		KeyID string `json:"key_id,omitempty"`
		// GuestOf is the collection that its guest code opens (lending.go).
		GuestOf string `json:"guest_of,omitempty"`
	}
	keys, out := s.deviceKeys.of(), make([]device, len(ds))
	guests, err := s.guestsOf()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	for i, d := range ds {
		out[i] = device{d, keys[d.ID], guests[keys[d.ID]]}
	}
	writeJSON(w, map[string]any{"devices": out})
}

package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// guessing is a guarded handler with the password "right" and its own clock.
type guessing struct {
	h     http.Handler
	clock time.Time
}

func newGuessing() *guessing {
	g := &guessing{clock: time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)}
	guard := newGuessGuard()
	guard.now = func() time.Time { return g.clock }
	g.h = requireAuth(okHandler, "right", "", "guest", guard, nil)
	return g
}

func (g *guessing) try(from, pass string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/library", nil)
	r.RemoteAddr = from + ":5000"
	if pass != "" {
		r.Header.Set("Authorization", basic("spinrack", pass))
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	g.h.ServeHTTP(w, r)
	return w
}

func (g *guessing) want(t *testing.T, code int, from, pass string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	w := g.try(from, pass, headers...)
	if w.Code != code {
		t.Fatalf("%s with %q: %d, want %d", from, pass, w.Code, code)
	}
	return w
}

func TestTenWrongPasswordsMakeADeviceWait(t *testing.T) {
	g := newGuessing()
	for i := range freeGuesses {
		g.want(t, 401, "10.0.0.5", fmt.Sprint("guess", i))
	}
	w := g.want(t, 429, "10.0.0.5", "one more")
	if w.Header().Get("Retry-After") != "30" || !strings.Contains(w.Body.String(), "Try again in 30 seconds") {
		t.Errorf("answer %v %q", w.Header(), w.Body)
	}
	g.want(t, 429, "10.0.0.5", "right") // or it could guess on
	g.want(t, 200, "10.0.0.6", "right") // elsewhere it works
	g.want(t, 401, "10.0.0.5", "")      // a browser that asks first

	g.clock = g.clock.Add(31 * time.Second)
	g.want(t, 200, "10.0.0.5", "right")

	// Guessing on makes it wait longer each time.
	total := time.Duration(0)
	for i := range 8 {
		g.want(t, 401, "10.0.0.5", fmt.Sprint("later", i))
		w := g.want(t, 429, "10.0.0.5", "x")
		var s int
		fmt.Sscan(w.Header().Get("Retry-After"), &s)
		total += time.Duration(s) * time.Second
		g.clock = g.clock.Add(time.Duration(s) * time.Second)
	}
	if total < 45*time.Minute {
		t.Errorf("8 more guesses took %v", total)
	}
	g.clock = g.clock.Add(2 * time.Hour)
	g.want(t, 401, "10.0.0.5", "typo") // forgotten by then
}

func TestMistypingAFewTimesStillGetsIn(t *testing.T) {
	g := newGuessing()
	for i := range freeGuesses - 1 {
		g.want(t, 401, "10.0.0.5", fmt.Sprint("typo", i))
	}
	g.want(t, 200, "10.0.0.5", "right")
}

// An iPad with an old password asks for a hundred covers with it.
func TestTheSameOldPasswordCountsOnce(t *testing.T) {
	g := newGuessing()
	for range 200 {
		g.want(t, 401, "10.0.0.5", "last year's")
	}
	g.want(t, 200, "10.0.0.5", "right")
}

// Behind one address (a proxy, a VPN) someone guesses while others read.
func TestSignedInDeviceKeepsWorkingBesideAGuesser(t *testing.T) {
	g := newGuessing()
	g.want(t, 200, "10.0.0.1", "right", "X-Device-ID", "ipad")
	for i := range freeGuesses {
		g.want(t, 401, "10.0.0.1", fmt.Sprint("guess", i), "X-Device-ID", fmt.Sprint("new", i))
	}
	g.want(t, 429, "10.0.0.1", "right", "X-Device-ID", "guesser")
	g.want(t, 200, "10.0.0.1", "right", "X-Device-ID", "ipad")
}

func TestForwardedAddressOnlyFromThisComputer(t *testing.T) {
	g := newGuessing()
	// A proxy here: each device behind it counts for itself.
	for i := range freeGuesses {
		g.want(t, 401, "127.0.0.1", fmt.Sprint("guess", i), "X-Forwarded-For", "1.1.1.1, 100.64.0.9")
	}
	g.want(t, 429, "127.0.0.1", "x", "X-Forwarded-For", "2.2.2.2, 100.64.0.9")
	g.want(t, 200, "127.0.0.1", "right", "X-Forwarded-For", "100.64.0.10")
	// From elsewhere the header is made up.
	for i := range freeGuesses {
		g.want(t, 401, "10.0.0.5", fmt.Sprint("guess", i), "X-Forwarded-For", fmt.Sprint("9.9.9.", i))
	}
	g.want(t, 429, "10.0.0.5", "x", "X-Forwarded-For", "9.9.9.200")
}

// KOReader's two ways in share the same count.
func TestGuessingThroughKosyncWaitsToo(t *testing.T) {
	srv := newTestServer(t)
	srv.AuthOff, srv.Password, srv.guesses = false, "right", newGuessGuard()
	h := srv.NewRouter()
	do := func(r *http.Request) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	register := func(pass string) int {
		return do(httptest.NewRequest("POST", "/kosync/users/create", strings.NewReader(`{"username":"a","password":"`+pass+`"}`)))
	}
	login := func(key string) int {
		r := httptest.NewRequest("GET", "/kosync/users/auth", nil)
		r.Header.Set("x-auth-user", "a")
		r.Header.Set("x-auth-key", key)
		return do(r)
	}
	for i := range freeGuesses / 2 {
		if a, b := register(fmt.Sprint("a", i)), login(fmt.Sprint("b", i)); a != 402 || b != 401 {
			t.Fatalf("try %d: %d, %d", i, a, b)
		}
	}
	if a, b := register("c"), login("d"); a != 429 || b != 429 {
		t.Errorf("after ten: %d, %d, want 429", a, b)
	}
}

func TestGuessGuardForgetsWhenFull(t *testing.T) {
	g := newGuessGuard()
	r := httptest.NewRequest("GET", "/", nil)
	for i := range maxDevices + 50 {
		r.RemoteAddr = fmt.Sprintf("10.%d.%d.%d:1", i>>16, i>>8&255, i&255)
		g.check(r, "x", false, false)
	}
	if len(g.devices) > maxDevices {
		t.Errorf("%d devices remembered", len(g.devices))
	}
}

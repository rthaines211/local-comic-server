package server

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
	"time"
)

// crossOrigin tells a web page on another site from everything else. Browsers
// resend Basic credentials on any request, so such a page could otherwise
// change the library. It goes by Sec-Fetch-Site, and by Origin against Host
// where there is none: browsers leave Sec-Fetch-Site out for a plain http
// address on the home network, which is how most people reach LCS. Apps send
// neither header and pass. GET, HEAD and OPTIONS always pass, so they must
// never change anything.
var crossOrigin http.CrossOriginProtection

// refuseCrossSite answers 403 to a write that comes from another site's page.
func refuseCrossSite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if crossOrigin.Check(r) != nil {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAuth gates every request except GET /healthz and /connect, where six
// digits are typed (connect_code.go). A browser at / gets a welcome page first
// (web_pages.go). It accepts
// HTTP Basic (any username, password must match) or, when apiKey is set,
// "Authorization: Bearer <apiKey>". /kosync/ paths use kosyncAuth instead. A
// device that keeps guessing is made to wait (guessGuard).
func RequireAuth(next http.Handler, password, apiKey string) http.Handler {
	return requireAuth(next, password, apiKey, "", newGuessGuard(), nil)
}

// requireAuth also takes the guest password, "" for none. What such a request
// may do is up to onlyReads. /kosync/ doesn't take it: all it does is keep one
// person's places. keys are those of single devices (device_keys.go), nil for none;
// /kosync/ doesn't take them either.
func requireAuth(next http.Handler, password, apiKey, guestPassword string, guard *guessGuard, keys *deviceKeys) http.Handler {
	eq := func(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
	guarded := refuseCrossSite(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == connectPath {
			guarded.ServeHTTP(w, r) // for a device that has no password yet
			return
		}
		if wantsWelcome(r) {
			welcome(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, kosyncPrefix) {
			kosyncAuth(w, r, next, password, apiKey, guard) // KOReader's x-auth-* headers
			return
		}
		ok, secret, guest := false, "", false
		var key keyAnswer
		var lent *lentKey
		var gone context.Context
		if _, pass, has := r.BasicAuth(); has {
			ok, secret = password != "" && eq(pass, password), pass
			if !ok && guestPassword != "" && eq(pass, guestPassword) {
				ok, guest = true, true
			}
			if !ok {
				key, lent, gone = keys.check(r, pass)
				ok = key == keyRight
				guest = ok && lent != nil
			}
		} else if tok, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); found {
			// An empty configured key must never match an empty token.
			ok, secret = apiKey != "" && eq(tok, apiKey), tok
		}
		// A device that was shut out goes on asking with its key. That is no guess.
		if secret != "" && key != keyRefused {
			var wait time.Duration
			if ok, wait = guard.check(r, secret, ok, guest); wait > 0 {
				http.Error(w, tooMany(w, wait), http.StatusTooManyRequests)
				return
			}
		}
		if !ok {
			if lent != nil {
				http.Error(w, lentEnded, http.StatusUnauthorized)
				return
			}
			refuse(w, r)
			return
		}
		if guest {
			r = r.WithContext(context.WithValue(r.Context(), guestKey{}, true))
		}
		if gone != nil {
			// Once the key is removed, what the device has open ends too.
			ctx, end := context.WithCancel(context.WithValue(r.Context(), byKey{}, true))
			defer end()
			defer context.AfterFunc(gone, end)()
			r = r.WithContext(ctx)
		}
		if lent != nil {
			ctx, end := context.WithDeadline(context.WithValue(r.Context(), lentKeyKey{}, lent), lent.Until)
			defer end()
			r = r.WithContext(ctx)
		}
		guarded.ServeHTTP(w, r)
	})
}

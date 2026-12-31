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

// RequireAuth gates every request except GET /healthz and OPTIONS. It accepts
// HTTP Basic (any username, password must match) or, when apiKey is set,
// "Authorization: Bearer <apiKey>". /kosync/ paths use kosyncAuth instead. A
// device that keeps guessing is made to wait (guessGuard).
func RequireAuth(next http.Handler, password, apiKey string) http.Handler {
	return requireAuth(next, password, apiKey, "", newGuessGuard())
}

// requireAuth also takes the guest password, "" for none. What such a request
// may do is up to onlyReads. /kosync/ doesn't take it: all it does is keep one
// person's places.
func requireAuth(next http.Handler, password, apiKey, guestPassword string, guard *guessGuard) http.Handler {
	eq := func(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
	guarded := refuseCrossSite(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions || (r.Method == http.MethodGet && r.URL.Path == "/healthz") {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, kosyncPrefix) {
			kosyncAuth(w, r, next, password, apiKey, guard) // KOReader's x-auth-* headers
			return
		}
		ok, secret, guest := false, "", false
		if _, pass, has := r.BasicAuth(); has {
			ok, secret = password != "" && eq(pass, password), pass
			if !ok && guestPassword != "" && eq(pass, guestPassword) {
				ok, guest = true, true
			}
		} else if tok, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); found {
			// An empty configured key must never match an empty token.
			ok, secret = apiKey != "" && eq(tok, apiKey), tok
		}
		if secret != "" {
			var wait time.Duration
			if ok, wait = guard.check(r, secret, ok, guest); wait > 0 {
				http.Error(w, tooMany(w, wait), http.StatusTooManyRequests)
				return
			}
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="LCS", charset="UTF-8"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if guest {
			r = r.WithContext(context.WithValue(r.Context(), guestKey{}, true))
		}
		guarded.ServeHTTP(w, r)
	})
}

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })

func basic(u, p string) string {
	r, _ := http.NewRequest("GET", "/", nil)
	r.SetBasicAuth(u, p)
	return r.Header.Get("Authorization")
}

func TestRequireAuth(t *testing.T) {
	h := RequireAuth(okHandler, "p:ss wörd", "key123")
	cases := []struct {
		name, method, path, authz, site string
		want                            int
	}{
		{"no creds", "GET", "/library", "", "", 401},
		{"healthz open", "GET", "/healthz", "", "", 200},
		{"options without a password", "OPTIONS", "/library", "", "", 401},
		{"basic ok any user", "GET", "/library", basic("whoever", "p:ss wörd"), "", 200},
		{"basic wrong", "GET", "/library", basic("x", "nope"), "", 401},
		{"bearer ok", "GET", "/library", "Bearer key123", "", 200},
		{"bearer wrong", "GET", "/library", "Bearer nope", "", 401},
		{"admin gated", "GET", "/_admin/", "", "", 401},
		{"status page gated", "GET", "/", "", "", 401},
		{"cross-site write refused", "POST", "/library/refresh", basic("x", "p:ss wörd"), "cross-site", 403},
		{"same-origin write ok", "POST", "/library/refresh", basic("x", "p:ss wörd"), "same-origin", 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, c.path, nil)
			if c.authz != "" {
				req.Header.Set("Authorization", c.authz)
			}
			if c.site != "" {
				req.Header.Set("Sec-Fetch-Site", c.site)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Fatalf("got %d want %d", rec.Code, c.want)
			}
			if c.want == 401 && rec.Header().Get("WWW-Authenticate") != `Basic realm="LCS", charset="UTF-8"` {
				t.Fatalf("WWW-Authenticate = %q", rec.Header().Get("WWW-Authenticate"))
			}
		})
	}
}

// Every way into the server refuses a write from another site's page: with the
// password, over kosync, and with the password turned off.
func TestOtherSitesCantWrite(t *testing.T) {
	const pw = "pw"
	cases := []struct {
		name, method, origin, site string
		refused                    bool
	}{
		{"app: neither header", "PUT", "", "", false},
		{"other site, plain http: Origin only", "PUT", "http://evil.example", "", true},
		{"other site: Sec-Fetch-Site only", "PUT", "", "cross-site", true},
		{"other site: both", "PUT", "https://evil.example", "cross-site", true},
		{"other site hiding its name", "PUT", "null", "", true},
		{"another port on this machine", "PUT", "http://mac.local:3000", "", true},
		{"another port, newer browser", "PUT", "http://mac.local:3000", "same-site", true},
		{"other site deletes", "DELETE", "http://evil.example", "", true},
		{"other site posts a form", "POST", "http://evil.example", "", true},
		{"LCS's own page", "PUT", "http://mac.local:8081", "", false},
		{"LCS's own page, newer browser", "PUT", "http://mac.local:8081", "same-origin", false},
		{"LCS's own page behind a TLS proxy", "PUT", "https://mac.local:8081", "same-origin", false},
		{"other site reads", "GET", "http://evil.example", "", false},
	}
	for _, authOff := range []bool{false, true} {
		s := &Server{Password: pw, AuthOff: authOff}
		h := s.NewRouter()
		for _, path := range []string{"/no-such-path", "/kosync/no-such-path"} {
			for _, c := range cases {
				req := httptest.NewRequest(c.method, "http://mac.local:8081"+path, nil)
				req.SetBasicAuth("spinrack", pw)
				if c.origin != "" {
					req.Header.Set("Origin", c.origin)
				}
				if c.site != "" {
					req.Header.Set("Sec-Fetch-Site", c.site)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				want := http.StatusNotFound // past the gate
				if c.refused {
					want = http.StatusForbidden
				}
				if rec.Code != want {
					t.Errorf("authOff=%v %s %s: got %d want %d", authOff, path, c.name, rec.Code, want)
				}
			}
		}
	}
}

func TestRequireAuthEmptyAPIKeyNeverMatches(t *testing.T) {
	h := RequireAuth(okHandler, "pw", "")
	for _, authz := range []string{"Bearer ", "Bearer"} {
		req := httptest.NewRequest("GET", "/library", nil)
		req.Header.Set("Authorization", authz)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Fatalf("%q: got %d want 401", authz, rec.Code)
		}
	}
}

// No part of LCS or SpinRack runs in a web page of another site, so none may
// read an answer, also not where the browser asks first.
func TestNoOtherSiteReadsAnswers(t *testing.T) {
	for _, authOff := range []bool{false, true} {
		h := (&Server{Password: "pw", AuthOff: authOff}).NewRouter()
		for _, method := range []string{"GET", "OPTIONS"} {
			for _, path := range []string{"/healthz", "/library", "/kosync/healthcheck"} {
				req := httptest.NewRequest(method, path, nil)
				req.Header.Set("Origin", "https://elsewhere.example")
				req.Header.Set("Access-Control-Request-Method", "GET")
				if method == "GET" && path == "/library" {
					req.Header.Set("Authorization", basic("x", "wrong"))
				}
				rec := httptest.NewRecorder()
				func() {
					defer func() { recover() }() // no Store: only the headers matter
					h.ServeHTTP(rec, req)
				}()
				for name := range rec.Header() {
					if strings.HasPrefix(name, "Access-Control-") {
						t.Errorf("authOff=%v %s %s sends %s", authOff, method, path, name)
					}
				}
			}
		}
	}
}

func TestRequireAuthEmptyPasswordNeverMatches(t *testing.T) {
	req := httptest.NewRequest("GET", "/library", nil)
	req.Header.Set("Authorization", basic("x", ""))
	rec := httptest.NewRecorder()
	RequireAuth(okHandler, "", "").ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("got %d want 401", rec.Code)
	}
}

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const browserAccept = "text/html,application/xhtml+xml,*/*;q=0.8"

// A browser without a password learns which app opens this, and nothing else.
func TestWelcomeWithoutAPassword(t *testing.T) {
	s := newSignIns(t)
	s.srv.Store.DB().Exec(`INSERT INTO series(id,name,folder_path) VALUES('x','Secret Series','/x')`)
	ask := func(method, target, accept, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://nas.local:8081"+target, nil)
		req.Header.Set("Accept", accept)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		return rec
	}
	rec := ask("GET", "/", browserAccept, "")
	body := rec.Body.String()
	if rec.Code != 200 || rec.Header().Get("WWW-Authenticate") != "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d %v", rec.Code, rec.Header())
	}
	for _, want := range []string{"SpinRack", "<code>http://nas.local:8081</code>", `href="/?sign-in"`, `href="/connect"`, "ct=lcs-server", "<svg "} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, not := range append([]string{"series", "Series", "version", "Docker", "GUTTER", "<!--mark", "<!--store", "/*page"}, s.srv.ComicDirs...) {
		if strings.Contains(body, not) {
			t.Errorf("a stranger is told %q", not)
		}
	}
	// Nothing on it loads from elsewhere.
	for _, bad := range []string{"<img", "<link", "src=", "url(", "@import"} {
		if strings.Contains(body, bad) {
			t.Errorf("body must not contain %q", bad)
		}
	}
	for _, c := range []struct{ what, method, target, accept, auth string }{
		{"the sign-in link asks", "GET", "/?sign-in", browserAccept, ""},
		{"a wrong password asks again", "GET", "/", browserAccept, basic("x", "nope")},
		{"an app", "GET", "/", "*/*", ""},
		{"an app that says nothing", "GET", "/", "", ""},
		{"another page", "GET", "/library", browserAccept, ""},
		{"a change", "POST", "/", browserAccept, ""},
	} {
		if rec := ask(c.method, c.target, c.accept, c.auth); rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s: %d %v", c.what, rec.Code, rec.Header())
		}
	}
	for _, target := range []string{"/", "/?sign-in"} {
		if rec := ask("GET", target, browserAccept, basic("x", s.srv.Password)); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Get the app") || strings.Contains(rec.Body.String(), "Is this your server?") {
			t.Errorf("%s with the password: %d", target, rec.Code)
		}
	}
}

// Opened on the server itself there is no address an iPad could use, and the
// network's own addresses are for who signs in.
func TestWelcomeKeepsTheNetworkToItself(t *testing.T) {
	for _, host := range []string{"localhost:8081", "127.0.0.1:8081", `"><b>x`} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		welcome(rec, req)
		if body := rec.Body.String(); strings.Contains(body, host) || host[0] != '"' && strings.Contains(body, "<code>") {
			t.Errorf("%s is shown", host)
		}
	}
}

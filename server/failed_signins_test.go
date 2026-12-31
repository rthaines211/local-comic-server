package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/cache"
	"github.com/rthaines211/gutter-server/store"
)

type signIns struct {
	*testing.T
	srv *Server
	h   http.Handler
	now time.Time
}

func newSignIns(t *testing.T) *signIns {
	st := newTestServer(t).Store
	srv := NewServer([]string{t.TempDir()}, st, cache.NewLRU(4))
	srv.Password = "right"
	srv.deviceGo = func(f func()) { f() }
	s := &signIns{T: t, srv: srv, now: time.Now().Add(-2 * time.Hour)}
	srv.guesses.now = func() time.Time { return s.now }
	s.h = srv.NewRouter()
	return s
}

func (s *signIns) try(addr, device, password string) int {
	req := httptest.NewRequest("GET", "/queues", nil)
	req.RemoteAddr = addr + ":5000"
	if device != "" {
		req.Header.Set("X-Device-ID", "id of "+device)
		req.Header.Set("X-Device-Name", device)
	}
	req.SetBasicAuth("spinrack", password)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec.Code
}

func (s *signIns) notices() []store.Notice {
	s.Helper()
	ns, err := s.srv.Store.Notices()
	if err != nil {
		s.Fatal(err)
	}
	return ns
}

func TestThreeWrongPasswordsAreOneLine(t *testing.T) {
	s := newSignIns(t)
	for i := range 3 {
		if i > 0 && len(s.notices()) != 0 {
			t.Errorf("told after %d: %v", i, s.notices())
		}
		if code := s.try("192.168.1.66", "", fmt.Sprint("guess", i)); code != 401 {
			t.Fatal(code)
		}
		s.now = s.now.Add(time.Minute)
	}
	ns := s.notices()
	if len(ns) != 1 || !strings.Contains(ns[0].Text, "3 wrong passwords came from 192.168.1.66") ||
		!strings.Contains(ns[0].Text, s.now.Add(-time.Minute).Format("January 2 at 3:04 PM")) {
		t.Fatalf("%+v", ns)
	}
	if err := s.srv.Store.ForgetNotice(ns[0].ID); err != nil || len(s.notices()) != 0 {
		t.Errorf("OK doesn't make it go: %v %v", err, s.notices())
	}
}

func TestGuestsAreNotToldWhoTriedToGetIn(t *testing.T) {
	s := newSignIns(t)
	s.srv.GuestPassword = "guest"
	s.h = s.srv.NewRouter()
	for i := range 3 {
		s.try("192.168.1.66", "", fmt.Sprint("guess", i))
	}
	for password, told := range map[string]bool{"right": true, "guest": false} {
		req := httptest.NewRequest("GET", "/", nil)
		req.SetBasicAuth("x", password)
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "192.168.1.66") != told {
			t.Errorf("%s: %d, wanted it told: %v", password, rec.Code, told)
		}
	}
}

func TestMistypingIsForgotten(t *testing.T) {
	s := newSignIns(t)
	s.try("192.168.1.7", "Ann's iPad", "rihgt")
	s.try("192.168.1.7", "Ann's iPad", "righ")
	if code := s.try("192.168.1.7", "Ann's iPad", "right"); code != 200 {
		t.Fatal(code)
	}
	s.try("192.168.1.7", "Ann's iPad", "Right")
	if ns := s.notices(); len(ns) != 0 {
		t.Errorf("%+v", ns)
	}
}

func TestAnOldPasswordLeftOnAnIPad(t *testing.T) {
	s := newSignIns(t)
	for range 5 { // over more than an hour, after which the guard has forgotten it
		for range 20 { // each cover on the page
			s.try("192.168.1.8", "Old iPad", "last year's")
		}
		s.now = s.now.Add(25 * time.Minute)
	}
	ns := s.notices()
	if len(ns) != 1 || !strings.Contains(ns[0].Title, "keeps using") || !strings.Contains(ns[0].Text, "192.168.1.8 (Old iPad)") {
		t.Fatalf("%+v", ns)
	}
	// Another device behind the same address says nothing about this one.
	s.try("192.168.1.8", "Another", "right")
	if len(s.notices()) != 1 {
		t.Error("another device made it go")
	}
	s.try("192.168.1.8", "Old iPad", "right")
	if ns := s.notices(); len(ns) != 0 {
		t.Errorf("still told after the right password: %+v", ns)
	}
}

func TestAGuesserWhoGotIn(t *testing.T) {
	s := newSignIns(t)
	for i := range 4 {
		s.try("10.0.0.9", "x", fmt.Sprint(i))
	}
	s.try("10.0.0.9", "x", "right")
	if ns := s.notices(); len(ns) != 1 || !strings.Contains(ns[0].Text, "had the right one") {
		t.Errorf("%+v", ns)
	}
}

func TestManyAddressesStayFew(t *testing.T) {
	s := newSignIns(t)
	for a := range 150 {
		for i := range 3 {
			s.try(fmt.Sprintf("10.0.1.%d", a), "", fmt.Sprint(i))
		}
	}
	var rows int
	s.srv.Store.DB().QueryRow(`SELECT COUNT(*) FROM failed_signins`).Scan(&rows)
	if ns := s.notices(); len(ns) != 5 || rows > 100 {
		t.Errorf("%d told, %d kept", len(ns), rows)
	}
}

func TestStrangersNamesAreOneShortLine(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Device-Name", "a\nb\u202e\x1b[31m "+strings.Repeat("ж", 500))
	if got := deviceName(req); strings.ContainsAny(got, "\n\x1b\u202e") || len([]rune(got)) > 40 {
		t.Errorf("%q", got)
	}
}

func TestBrowsersGetHelpAppsDoNot(t *testing.T) {
	s := newSignIns(t)
	ask := func(accept string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/library", nil)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		if rec.Code != 401 || !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Basic ") {
			t.Errorf("%q: %d %v", accept, rec.Code, rec.Header())
		}
		return rec
	}
	page := ask("text/html,application/xhtml+xml,*/*;q=0.8")
	if !strings.Contains(page.Body.String(), "Read on your iPad") {
		t.Error(page.Body)
	}
	for _, dir := range s.srv.ComicDirs {
		if strings.Contains(page.Body.String(), dir) {
			t.Error("the page tells where the comics are")
		}
	}
	for _, accept := range []string{"", "*/*", "application/json", "image/*"} {
		if got := ask(accept).Body.String(); got != "unauthorized\n" {
			t.Errorf("%q: %q", accept, got)
		}
	}
}

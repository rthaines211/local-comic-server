package server

import (
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func withNets(t *testing.T, cidrs ...string) {
	was := ownNets
	t.Cleanup(func() { ownNets = was })
	var nets []*net.IPNet
	for _, c := range cidrs {
		ip, n, err := net.ParseCIDR(c)
		if err != nil {
			t.Fatal(err)
		}
		n.IP = ip
		nets = append(nets, n)
	}
	ownNets = func() []*net.IPNet { return nets }
}

func TestWhoComesFromOutside(t *testing.T) {
	withNets(t, "192.168.1.10/24", "2001:db8:1:200::10/64", "198.51.100.7/24")
	for _, c := range []struct{ addr, proto, forwarded, want string }{
		{"203.0.113.9:4", "", "", "203.0.113.9"},
		{"[2001:db8:9::1]:4", "", "", "2001:db8:9::1"},
		{"[::ffff:203.0.113.9]:4", "", "", "203.0.113.9"},
		{"192.168.1.66:4", "", "", ""},
		{"10.0.0.4:4", "", "", ""},
		{"172.17.0.1:4", "", "", ""},          // Docker's own
		{"100.101.102.103:4", "", "", ""},     // Tailscale
		{"[fd7a:115c:a1e0::1]:4", "", "", ""}, // Tailscale
		{"[fe80::1%eth0]:4", "", "", ""},
		{"[2001:db8:1:2ff::5]:4", "", "", ""},  // at home, whose IPv6 is public
		{"198.51.100.20:4", "", "", ""},        // a school's network of public addresses
		{"127.0.0.1:4", "", "203.0.113.9", ""}, // a proxy that doesn't say
		{"127.0.0.1:4", "https", "203.0.113.9", ""},
		{"127.0.0.1:4", "http", "203.0.113.9", "203.0.113.9"},
		{"127.0.0.1:4", "http", "192.168.1.66", ""},
		{"192.168.1.66:4", "http", "203.0.113.9", ""}, // anyone can say that
		{"odd", "", "", ""},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.addr
		if c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if got := fromOutside(r); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

func TestOutsideVisitIsToldOnce(t *testing.T) {
	withNets(t, "192.168.1.10/24")
	s := newSignIns(t)
	if code := s.try("192.168.1.66", "Ann's iPad", "right"); code != 200 || len(s.notices()) != 0 {
		t.Fatalf("at home: %d %v", code, s.notices())
	}
	if s.try("203.0.113.8", "Scanner", "admin"); len(s.notices()) != 0 {
		t.Errorf("a stranger who isn't let in: %v", s.notices())
	}
	s.try("203.0.113.9", "Phone", "right")
	s.try("203.0.113.10", "Tablet", "right")
	ns := s.notices()
	if len(ns) != 1 || ns[0].Kind != "outside_connection" || !strings.Contains(ns[0].Text, "203.0.113.10 (Tablet)") || !strings.Contains(ns[0].Text, "Tailscale") {
		t.Fatalf("%+v", ns)
	}
	if err := s.srv.Store.ForgetNotice(ns[0].ID); err != nil {
		t.Fatal(err)
	}
	s.try("203.0.113.11", "Laptop", "right")
	if ns := s.notices(); len(ns) != 0 {
		t.Errorf("told again after OK: %+v", ns)
	}
	if err := s.srv.Store.NoteOutside("203.0.113.12", "", time.Now().Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ns := s.notices(); len(ns) != 1 {
		t.Errorf("still going on a month later, and not told: %+v", ns)
	}
}

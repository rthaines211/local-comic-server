package server

import (
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/server/admin"
)

func statusBody(t *testing.T, srv *Server, target string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.HandleStatusPage(rec, httptest.NewRequest("GET", target, nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("want 200 text/html, got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	return rec.Body.String()
}

func TestStatusPageScanning(t *testing.T) {
	srv := newTestServer(t)
	ss := admin.NewScanState()
	ss.StartScan()
	ss.SetTotal(583)
	for range 120 {
		ss.IncrScanned()
	}
	srv.Admin = &admin.Admin{ScanState: ss}
	body := statusBody(t, srv, "/")
	for _, want := range []string{"Scanning", "120", "583"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
}

func TestStatusPageReady(t *testing.T) {
	srv := newTestServer(t)
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	for _, id := range []string{"a", "b", "c"} {
		srv.Store.DB().Exec(`INSERT INTO series(id,name,folder_path) VALUES(?,?,?)`, id, id, id)
	}
	body := statusBody(t, srv, "/")
	if !strings.Contains(body, "Ready") || !strings.Contains(body, "3 series") {
		t.Errorf("want Ready and 3 series, got %s", body)
	}
}

func TestStatusPageProviders(t *testing.T) {
	srv := newTestServer(t)
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	if body := statusBody(t, srv, "/"); !strings.Contains(body, "Matching: off") {
		t.Error("want Matching: off")
	}
}

func TestStatusPageServerURL(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest("GET", "http://h.example:8081/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	srv.HandleStatusPage(rec, req)
	if !strings.Contains(rec.Body.String(), "https://h.example:8081") {
		t.Errorf("want https url, got %s", rec.Body.String())
	}
}

func TestStatusPageEmptyLibraryExplainsLayout(t *testing.T) {
	srv := newTestServer(t)
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	srv.ComicDirs = []string{"/comics", "/<b>x"}
	body := statusBody(t, srv, "/")
	if !strings.Contains(body, "No series found in /comics, /&lt;b&gt;x.") ||
		!strings.Contains(body, "one folder per series with CBZ, CBR, PDF or comic ePUB files inside") {
		t.Errorf("want empty-library hint with escaped dirs, got %s", body)
	}
	if strings.Contains(body, "Ready") {
		t.Error("empty library must not say Ready")
	}
}

func TestStatusPageScanningBeforeTotal(t *testing.T) {
	srv := newTestServer(t)
	ss := admin.NewScanState()
	ss.StartScan()
	srv.Admin = &admin.Admin{ScanState: ss}
	body := statusBody(t, srv, "/")
	if !strings.Contains(body, `<p id="scan">Scanning…</p>`) || strings.Contains(body, "0 of 0") {
		t.Errorf("want bare Scanning… while total is 0, got %s", body)
	}
	if !strings.Contains(body, "s.total ?") {
		t.Error("poller must also skip counts while total is 0")
	}
}

func TestStatusPageGetTheApp(t *testing.T) {
	body := statusBody(t, newTestServer(t), "/")
	for _, want := range []string{
		"Get the app",
		`href="https://apps.apple.com/app/id6831270255?pt=129074378&amp;ct=lcs-server&amp;mt=8"`,
		`href="https://getspinrack.app"`,
		"<svg ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Contains(strings.ToLower(body), "gutter") {
		t.Error("the page still uses the old name")
	}
	// Self-contained: nothing on the page loads from the network.
	for _, bad := range []string{"<img", "<link", "src=", "url(", "@import"} {
		if strings.Contains(body, bad) {
			t.Errorf("body must not contain %q", bad)
		}
	}
}

func TestStatusPageOpenedOnTheServerItself(t *testing.T) {
	oldNetworks, oldContainer := networks, inContainer
	defer func() { networks, inContainer = oldNetworks, oldContainer }()
	inContainer = func() bool { return false }
	lan := network{"en0", false, net.IPv4(192, 168, 1, 5)}
	vpn := network{"utun3", true, net.IPv4(100, 90, 1, 2)}
	networks = func() []network {
		return []network{vpn, {"en0", false, net.ParseIP("fe80::1")}, {"en5", false, net.IPv4(169, 254, 3, 4)},
			{"docker0", false, net.IPv4(172, 17, 0, 1)}, lan}
	}
	srv := newTestServer(t)
	page := func(host string) string { return statusBody(t, srv, "http://"+host+"/") }

	for _, host := range []string{"localhost:8081", "127.0.0.1:8081", "[::1]:8081"} {
		body := page(host)
		if !strings.Contains(body, "<code>http://192.168.1.5:8081</code>") || strings.Contains(body, host) {
			t.Errorf("%s: want the LAN address only, got %s", host, body)
		}
		for _, no := range []string{"100.90", "169.254", "172.17", "fe80"} {
			if strings.Contains(body, no) {
				t.Errorf("%s: page must not offer %s", host, no)
			}
		}
	}
	// Any other address got the reader here, so it stays.
	if body := page("mac.local:8081"); !strings.Contains(body, "<code>http://mac.local:8081</code>") || strings.Contains(body, "192.168") {
		t.Errorf("want the address used, got %s", body)
	}

	networks = func() []network { return []network{vpn} }
	if body := page("localhost:8081"); !strings.Contains(body, "http://100.90.1.2:8081") {
		t.Error("a VPN is all there is: want its address")
	}
	networks = func() []network { return nil }
	if body := page("localhost:8081"); !strings.Contains(body, "isn't on a network") || strings.Contains(body, "localhost") {
		t.Error("without a network the page must say so")
	}
	networks = func() []network { return []network{lan} }
	inContainer = func() bool { return true }
	if body := page("localhost:9000"); !strings.Contains(body, "your computer's address</em>:9000") || strings.Contains(body, "192.168") {
		t.Errorf("in a container the address isn't known, got %s", body)
	}
}

// Safari on an iPad reads this for the bar that gets or opens SpinRack.
func TestStatusPageOpensSpinRack(t *testing.T) {
	if body := statusBody(t, newTestServer(t), "/"); !strings.Contains(body, `<meta name="apple-itunes-app" content="app-id=6831270255">`) {
		t.Errorf("no bar in %s", body[:600])
	}
}

// The license asks for a way to the code of the very version that runs.
func TestStatusPageLinksToItsCode(t *testing.T) {
	srv := newTestServer(t)
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	commit := strings.Repeat("ab", 20)
	defer func(was string) { admin.Commit = was }(admin.Commit)
	admin.Commit = commit
	if body := statusBody(t, srv, "/"); !strings.Contains(body, `<a href="https://github.com/rthaines211/local-comic-server/tree/`+commit+`">The code of this exact version</a>`) {
		t.Errorf("no link to the code: %s", body)
	}
	admin.Commit = "" // a test program knows no commit
	if body := statusBody(t, srv, "/"); !strings.Contains(body, `<a href="https://github.com/rthaines211/local-comic-server">Its code</a>`) {
		t.Errorf("no link at all: %s", body)
	}
}

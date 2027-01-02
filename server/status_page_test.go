package server

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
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
	for _, want := range []string{"LCS is reading your comics", "120 of 583 series so far.", `max="583" value="120"`} {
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
	if !strings.Contains(body, "Your comics are ready") || !strings.Contains(body, "3 series") || strings.Contains(body, "Scan Again<") {
		t.Errorf("want ready and 3 series, got %s", body)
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
	was := readFolder
	readFolder = func(string) ([]os.DirEntry, error) { return nil, nil }
	defer func() { readFolder = was }()
	body := statusBody(t, srv, "/")
	if !strings.Contains(body, "LCS looked in /comics, /&lt;b&gt;x. It lists CBZ, CBR, PDF and comic ePUB files.") ||
		!strings.Contains(body, "Scan Again</button>") {
		t.Errorf("want empty-library hint with escaped dirs, got %s", body)
	}
	if strings.Contains(body, "are ready") {
		t.Error("empty library must not say Ready")
	}
}

func TestStatusPageScanningBeforeTotal(t *testing.T) {
	srv := newTestServer(t)
	ss := admin.NewScanState()
	ss.StartScan()
	srv.Admin = &admin.Admin{ScanState: ss}
	body := statusBody(t, srv, "/")
	if !strings.Contains(body, `<p id="scan">It has just begun.</p>`) || strings.Contains(body, "0 of 0") {
		t.Errorf("want no counts while total is 0, got %s", body)
	}
	if !strings.Contains(body, "!s.total") {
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

// Each state says what is so and one thing to do next.
func TestStatusPageSaysWhatToDoNext(t *testing.T) {
	was, wasContainer := readFolder, inContainer
	defer func() { readFolder, inContainer = was, wasContainer }()
	inContainer = func() bool { return false }
	folder := map[string]error{}
	readFolder = func(dir string) ([]os.DirEntry, error) { return nil, folder[dir] }

	srv := newTestServer(t)
	ss := admin.NewScanState()
	srv.Admin = &admin.Admin{ScanState: ss}
	srv.ComicDirs = []string{"/a", "/b"}
	srv.Store.DB().Exec(`INSERT INTO series(id,name,folder_path) VALUES('x','X','/a/X')`)
	check := func(what string, want []string, not ...string) {
		t.Helper()
		body := statusBody(t, srv, "/")
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: no %q", what, w)
			}
		}
		for _, n := range append(not, "Matching", "<no value>") {
			if strings.Contains(body, n) {
				t.Errorf("%s: has %q", what, n)
			}
		}
		if strings.Count(body, `<section class="now`) != strings.Count(body, "Next:</strong>") {
			t.Errorf("%s: not one next step for each", what)
		}
	}
	check("ready", []string{"Your comics are ready", "1 series.", "Connect your iPad or iPhone below."}, "right now")

	folder["/b"] = fs.ErrNotExist
	check("gone", []string{"A comics folder isn", "/b is on a drive", "Connect that drive or share, then press Scan Again."}, "are ready", "/a is on")
	inContainer = func() bool { return true }
	check("gone in Docker", []string{"computer that runs Docker"})
	inContainer = func() bool { return false }

	folder["/b"] = fs.ErrPermission
	check("not allowed", []string{"LCS couldn&#39;t read a folder", "/b was left out", "ermission"}, "are ready")
	delete(folder, "/b")

	declareOffline(t, "/b")
	check("offline", []string{"/b is on a drive"}, "are ready")
	store.SetOfflineRoots(nil)

	ss.AddSkipped(skippedFolder("/a/Y", errors.New("input/output error")))
	check("skipped", []string{"/a/Y was left out", "Scan Again"})

	ss.StartScan() // and forgets what the last one skipped
	ss.FailScan(scanFailure(&rootError{"/b", fs.ErrNotExist}))
	folder["/b"] = fs.ErrNotExist
	check("failed", []string{"LCS couldn&#39;t finish looking through your comics", "LCS can&#39;t read /b.", "Press Scan Again once that is done."}, "/b is on a drive")
	delete(folder, "/b")

	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	srv.ComicDirs = nil
	check("no folder", []string{"know where your comics are", "comic_dirs"})
	srv.AppKey = "k"
	check("no folder in the app", []string{"then Add Folder"})
}

// A guest learns nothing of the folders and has nothing to repair.
func TestStatusPageForAGuest(t *testing.T) {
	srv := newTestServer(t)
	ss := admin.NewScanState()
	ss.AddSkipped(admin.SkippedFolder{Path: "/secret", Code: noAccess})
	srv.Admin = &admin.Admin{ScanState: ss}
	srv.ComicDirs = []string{"/secret"}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	srv.HandleStatusPage(rec, req.WithContext(context.WithValue(req.Context(), guestKey{}, true)))
	if body := rec.Body.String(); strings.Contains(body, "secret") || strings.Contains(body, "Scan Again<") || !strings.Contains(body, "shared with you") {
		t.Errorf("guest sees %s", body)
	}
}

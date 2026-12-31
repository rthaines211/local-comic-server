package server

import (
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
)

// In the quiet hours a drive that is away isn't asked, and LCS isn't called
// broken for it.
func TestHealthInQuietHours(t *testing.T) {
	quiet := true
	srv := &Server{ComicDirs: []string{"/nonexistent-media-root"}, Quiet: func() bool { return quiet }}
	health := func() int {
		w := httptest.NewRecorder()
		srv.HandleHealthz(w, httptest.NewRequest("GET", "/healthz", nil))
		return w.Code
	}
	if code := health(); code != 200 {
		t.Errorf("in the quiet hours: %d", code)
	}
	quiet = false
	if code := health(); code != 503 {
		t.Errorf("after them: %d", code)
	}
}

// Work in the background reads no comic in the quiet hours, and goes on after.
func TestBackgroundWorkWaitsForQuietHours(t *testing.T) {
	defer func(was time.Duration) { quietLook = was }(quietLook)
	quietLook = 5 * time.Millisecond
	defer func(was time.Duration) { scanDetailsTime = was }(scanDetailsTime)
	scanDetailsTime = 0
	srv, root := newTestServer(t), t.TempDir()
	srv.Admin = &admin.Admin{ScanState: admin.NewScanState()}
	var quiet atomic.Bool
	quiet.Store(true)
	srv.Quiet = quiet.Load
	for _, n := range []string{"1", "2", "3"} {
		realPages(t, filepath.Join(root, "Saga", "Saga 00"+n+".cbz"), 2)
	}
	scanInto(t, srv, root)
	unread := func() int {
		left, err := srv.Store.ListUnreadFiles()
		if err != nil {
			t.Fatal(err)
		}
		return len(left)
	}
	if unread() == 0 {
		t.Fatal("nothing to read")
	}
	r := StartDetailsReader(srv.Store, func() bool { return false }, srv.Quiet, nil)
	defer close(r.wake)
	askCheck(t, srv, "POST")
	time.Sleep(200 * time.Millisecond)
	if unread() == 0 {
		t.Error("the details were read in the quiet hours")
	}
	if s := checkUntil(t, srv, "waiting"); s.WaitingFor != "quiet_hours" || s.Checked != 0 {
		t.Errorf("the page check: %+v", s)
	}
	quiet.Store(false)
	for end := time.Now().Add(10 * time.Second); unread() > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the details weren't read after them")
		}
	}
	if s := checkUntil(t, srv, "done"); s.Checked != 3 {
		t.Errorf("the page check: %+v", s)
	}
}

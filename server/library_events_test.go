package server

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
)

// openEvents reads the stream over a real connection, as a device does.
func openEvents(t *testing.T, ts *httptest.Server, pass, device string) (versions chan string, gone chan struct{}) {
	t.Helper()
	req, _ := http.NewRequest("GET", ts.URL+"/library/events", nil)
	req.SetBasicAuth("spinrack", pass)
	req.Header.Set("X-Device-ID", device)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	t.Cleanup(func() { resp.Body.Close() })
	versions, gone = make(chan string, 20), make(chan struct{})
	go func() {
		defer close(gone)
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			if v, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				versions <- v
			}
		}
	}()
	return versions, gone
}

func nextVersion(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("nothing came")
		return ""
	}
}

func eventsServer(t *testing.T) (*Server, string, *httptest.Server) {
	t.Helper()
	srv, root := setupLibraryTest(t)
	look := eventsLook
	eventsLook = 50 * time.Millisecond
	srv.AuthOff, srv.Password, srv.guesses = false, "pw", newGuessGuard()
	if err := srv.UseDeviceKeys(filepath.Join(t.TempDir(), "device_keys.json")); err != nil {
		t.Fatal(err)
	}
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, admin.NewScanState()); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.NewRouter())
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close() // waits for the streams
		eventsLook = look
	})
	return srv, root, ts
}

// Task 844: a comic that a scan finds is told of within seconds.
func TestDevicesHearOfANewComic(t *testing.T) {
	srv, root, ts := eventsServer(t)
	versions, _ := openEvents(t, ts, "pw", "ipad")
	first := nextVersion(t, versions)
	time.Sleep(2100 * time.Millisecond) // past the second of the first scan
	for len(versions) > 0 {
		first = <-versions
	}

	comic, err := os.ReadFile("testdata/test.cbz")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "X-Men", "X-Men 099.cbz"), comic, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ScanLibrary(srv.ComicDirs, srv.Store, srv.CoverDir, admin.NewScanState()); err != nil {
		t.Fatal(err)
	}
	done := time.Now()
	if v := nextVersion(t, versions); v == first {
		t.Fatalf("the same version again: %s", v)
	}
	if took := time.Since(done); took > 3*time.Second {
		t.Errorf("took %v", took)
	}
	// And then it is quiet: one change, one sync.
	time.Sleep(1500 * time.Millisecond)
	if n := len(versions); n != 0 {
		t.Errorf("%d more events for one change", n)
	}

	// A device that comes back sees from the first line that it missed nothing.
	again, _ := openEvents(t, ts, "pw", "ipad")
	other, _ := openEvents(t, ts, "pw", "iphone")
	if a, b := nextVersion(t, again), nextVersion(t, other); a != b || a == first {
		t.Errorf("%s, %s, before the comic %s", a, b, first)
	}
}

// A device that is removed doesn't go on hearing what happens here.
func TestRemovingADeviceEndsItsEvents(t *testing.T) {
	srv, _, ts := eventsServer(t)
	_, lost := makeKey(t, srv)
	_, kept := makeKey(t, srv)
	a, gone := openEvents(t, ts, lost, "ipad")
	b, still := openEvents(t, ts, kept, "iphone")
	nextVersion(t, a)
	nextVersion(t, b)
	wantCode(t, "remove", asDevice(srv, "DELETE", "/devices/keys/"+srv.deviceKeys.of()["ipad"], "pw", "mac"), 204)
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Error("its stream stays open")
	}
	select {
	case <-still:
		t.Error("the other device's stream ended too")
	case <-time.After(300 * time.Millisecond):
	}
}

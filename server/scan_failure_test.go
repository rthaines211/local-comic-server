package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// The drive goes away in the middle of a scan: under a mount point that is
// still there, with it, or before the scan.
func TestFailedScanSaysWhy(t *testing.T) {
	for name, goAway := range map[string]func(t *testing.T, root string){
		"folder gone": func(t *testing.T, root string) { os.RemoveAll(root) },
		"empty folder on the startup disk": func(t *testing.T, root string) {
			devs := fakeDevices(t)
			setRootDevice(root, 1)
			emptyDir(t, root)
			devs[root] = 2
		},
		"every read fails": breakDrive,
		"gone while it scans": func(t *testing.T, root string) {
			asked := 0
			fakeDevices(t)
			fake := deviceOf
			deviceOf = func(p string) (uint64, bool) {
				if p == root {
					if asked++; asked > 2 {
						return 2, true
					}
				}
				return fake(p)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "My Drive")
			for _, s := range []string{"A", "B", "C", "D", "E", "F"} {
				addComics(t, root, s+"/"+s+" 001.cbz")
			}
			srv := newTestServer(t)
			if snap := mustScan(t, srv, root); snap.LastScanError != "" || snap.LastScanAt.IsZero() {
				t.Fatalf("a good scan: %+v", snap)
			}
			before := library(t, srv.Store)

			goAway(t, root)
			snap, err := scanWith(t, srv, root)
			if err == nil {
				t.Error("the scan counts as a good one")
			}
			if !strings.Contains(snap.LastScanError, root) || snap.LastScanFailedAt == nil || snap.IsScanning {
				t.Errorf("status: %q, %v, scanning %v", snap.LastScanError, snap.LastScanFailedAt, snap.IsScanning)
			}
			if !snap.LastScanAt.IsZero() {
				t.Error("a failed scan is told as the last scan")
			}
			wantLibrary(t, srv.Store, before...)
		})
	}
}

func TestStatusTellsFailureAndNotices(t *testing.T) {
	srv := newTestServer(t)
	ss := admin.NewScanState()
	srv.Admin = &admin.Admin{ScanState: ss, Store: srv.Store}
	srv.Store.AddNotice(store.Notice{Kind: store.NoticeLibrary, At: time.Now(), Title: "Library <damaged>", Text: "Went back."})
	ss.StartScan()
	ss.FailScan("LCS can't read /Volumes/Comics.")

	w := httptest.NewRecorder()
	srv.HandleScanStatus(w, httptest.NewRequest("GET", "/library/refresh/status", nil))
	var got struct {
		LastScanError string         `json:"last_scan_error"`
		Notices       []store.Notice `json:"notices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.LastScanError != "LCS can't read /Volumes/Comics." || len(got.Notices) != 1 || got.Notices[0].Text != "Went back." {
		t.Errorf("status = %+v", got)
	}
	w = httptest.NewRecorder()
	srv.HandleStatusPage(w, httptest.NewRequest("GET", "/", nil))
	for _, want := range []string{"finish looking through your comics", "/Volumes/Comics.", "Library &lt;damaged&gt;"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("the status page doesn't say %q", want)
		}
	}
	ss.StartScan()
	ss.FinishScan(admin.ScanResult{})
	if s := ss.Snapshot(); s.LastScanError != "" || s.LastScanFailedAt != nil {
		t.Errorf("after a good scan: %q, %v", s.LastScanError, s.LastScanFailedAt)
	}
}

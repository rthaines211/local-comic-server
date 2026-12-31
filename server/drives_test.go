//go:build unix

package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func driveTimes(t *testing.T, ask, answer time.Duration) {
	a, b, c := driveAskAfter, driveAnswerTime, driveQuickTime
	driveAskAfter, driveAnswerTime, driveQuickTime = ask, answer, 50*time.Millisecond
	t.Cleanup(func() { driveAskAfter, driveAnswerTime, driveQuickTime = a, b, c })
}

// stick puts a pipe in the place of a comic: whoever opens it waits, as on a
// drive that doesn't answer. free lets them go.
func stick(t *testing.T, path string) (free func()) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.Remove(path)
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Skip(err)
	}
	stop := make(chan struct{})
	ended := make(chan struct{})
	freed := false
	free = func() {
		if freed {
			return
		}
		freed = true
		os.Rename(path, path+".pipe")
		go func() {
			defer close(ended)
			for {
				if f, err := os.OpenFile(path+".pipe", os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
					f.Close()
				}
				select {
				case <-stop:
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}()
	}
	t.Cleanup(func() { free(); time.Sleep(50 * time.Millisecond); close(stop); <-ended })
	return free
}

// Task 816.
func TestStuckDrive(t *testing.T) {
	driveTimes(t, 100*time.Millisecond, 200*time.Millisecond)
	srv, good := coverServer(t)
	nas := t.TempDir()
	colorComic(t, filepath.Join(nas, "Saga", "Saga 001.cbz"), "", 2, red)
	colorComic(t, filepath.Join(nas, "Saga", "Saga 002.cbz"), "", 2, red)
	colorComic(t, filepath.Join(good, "Bone", "Bone 001.cbz"), "", 2, green)
	mustScan(t, srv, nas, good)
	h := srv.NewRouter()
	one, two := "/comics/"+pathToID("Saga/Saga 001.cbz"), "/comics/"+pathToID("Saga/Saga 002.cbz")
	wantCover(t, srv, one+"/cover", "red 400x600")
	get(h, one+"/pages/1/thumbnail")

	path := filepath.Join(nas, "Saga", "Saga 001.cbz")
	free := stick(t, path)
	for _, url := range []string{one + "/pages/0", one + "/info", two + "/pages/0", two + "/cover", two + "/download"} {
		start := time.Now()
		rec := get(h, url)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"drive_stuck"`) {
			t.Errorf("%s: %d %s", url, rec.Code, rec.Body)
		}
		if took := time.Since(start); took > time.Second {
			t.Errorf("%s took %s", url, took)
		}
	}
	// What is saved still shows, and so do the comics on other drives.
	wantCover(t, srv, one+"/cover", "red 400x600")
	if rec := get(h, one+"/pages/1/thumbnail"); rec.Code != 200 {
		t.Errorf("saved preview: %d", rec.Code)
	}
	if rec := get(h, "/comics/"+pathToID("Bone/Bone 001.cbz")+"/pages/0"); rec.Code != 200 {
		t.Errorf("another drive: %d %s", rec.Code, rec.Body)
	}
	all, _ := srv.Store.ListSeries()
	if len(all) != 2 {
		t.Errorf("%d series", len(all))
	}

	free()
	colorComic(t, path, "", 2, red)
	eventually(t, "the drive is back", func() bool { return get(h, one+"/pages/0").Code == 200 && get(h, two+"/pages/0").Code == 200 })
}

// A drive that is only slow gets all the time it needs.
func TestSlowDrive(t *testing.T) {
	driveTimes(t, 20*time.Millisecond, 200*time.Millisecond)
	srv, root := coverServer(t)
	colorComic(t, filepath.Join(root, "Saga", "Saga 001.cbz"), "", 2, red)
	h := srv.minding(srv.comicOfRequest, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(600 * time.Millisecond)
		w.Header().Set("X-Page", "1")
		w.WriteHeader(http.StatusTeapot)
		w.Write([]byte("page"))
	})
	req := httptest.NewRequest("GET", "/", nil)
	req.SetPathValue("id", pathToID("Saga/Saga 001.cbz"))
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusTeapot || rec.Body.String() != "page" || rec.Header().Get("X-Page") != "1" {
		t.Errorf("%d %q %v", rec.Code, rec.Body, rec.Header())
	}
}

package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

func (s *liveServer) send(method, path, body string) int {
	s.t.Helper()
	req, _ := http.NewRequest(method, s.base+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// Nobody's comics are written into before they turn that on: not with a new
// setup, whose settings don't say, and not after an update from LCS 1.3, whose
// settings say off. The last case turns it on, so the wait is known to be long enough.
func TestNothingIsWrittenIntoComicsUntilItIsTurnedOn(t *testing.T) {
	for name, line := range map[string]string{
		"a new setup": "", "an update from 1.3": "writeback_disabled: true\n",
	} {
		t.Run(name, func(t *testing.T) {
			lib := filepath.Join(t.TempDir(), "comics")
			rel := "Moon Tales/Moon Tales 001.cbz"
			file := filepath.Join(lib, rel)
			comic(t, file, 0)
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			s := startLiveSaying(t, t.TempDir(), "k", line, nil, lib)
			s.until("the series", func() bool { return s.lists("Moon Tales") })
			isOn := func() bool {
				code, body := s.get("/admin/writeback")
				if code != 200 {
					t.Fatalf("GET /admin/writeback: %d %s", code, body)
				}
				return strings.Contains(body, `"enabled":true`)
			}
			if isOn() {
				t.Fatal("writing into comics is on without anyone asking")
			}
			// A series is listed a moment before its comics are.
			s.until("a title to be typed", func() bool {
				return s.send("PATCH", "/comics/"+store.PathToID(rel)+"/metadata", `{"title":"The Far Side"}`)/100 == 2
			})
			same := func() bool {
				now, err := os.ReadFile(file)
				return err == nil && bytes.Equal(now, before)
			}
			time.Sleep(3 * time.Second)
			if !same() {
				t.Fatal("the comic was written into")
			}
			if _, err := os.Stat(filepath.Join(lib, ".lcs-originals")); !os.IsNotExist(err) {
				t.Fatalf("a folder for originals: %v", err)
			}
			if code := s.send("PUT", "/admin/writeback", `{"enabled":true,"keep_originals":true}`); code/100 != 2 {
				t.Fatalf("turning it on: %d", code)
			}
			s.until("the comic to be written once it's on", func() bool { return isOn() && !same() })
			if kept, err := os.ReadFile(filepath.Join(lib, ".lcs-originals", rel)); err != nil || !bytes.Equal(kept, before) {
				t.Fatalf("the original wasn't kept: %v", err)
			}
		})
	}
}

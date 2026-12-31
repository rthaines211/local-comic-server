package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// SpinRack knows an LCS at a new address by this id.
func TestServerIDInHealthzAndSync(t *testing.T) {
	srv := newTestServer(t)
	id, err := srv.Store.ServerID()
	if err != nil {
		t.Fatal(err)
	}
	h := srv.NewRouter()
	line := "\nserver_id: " + id + "\n"
	if w := get(h, "/healthz"); w.Code != 200 || !strings.Contains(w.Body.String(), line) {
		t.Errorf("healthz: %d %s", w.Code, w.Body)
	}
	var sync struct {
		ServerID string `json:"server_id"`
	}
	if err := json.Unmarshal(get(h, "/sync?since=0").Body.Bytes(), &sync); err != nil || sync.ServerID != id {
		t.Errorf("sync: %q, %v", sync.ServerID, err)
	}
	// A folder it can't read doesn't make it another LCS.
	os.RemoveAll(srv.ComicDirs[0])
	if w := get(h, "/healthz"); w.Code != 503 || !strings.Contains(w.Body.String(), line) {
		t.Errorf("healthz without its folder: %d %s", w.Code, w.Body)
	}
}

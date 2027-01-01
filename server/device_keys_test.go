package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func keyServer(t *testing.T) *Server {
	t.Helper()
	srv, _ := seenServer(t)
	srv.guesses = newGuessGuard()
	if err := srv.UseDeviceKeys(filepath.Join(t.TempDir(), "device_keys.json")); err != nil {
		t.Fatal(err)
	}
	return srv
}

func asDevice(srv *Server, method, path, pass, device string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	r.SetBasicAuth("spinrack", pass)
	if device != "" {
		r.Header.Set("X-Device-ID", device)
		r.Header.Set("X-Device-Name", device)
	}
	w := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(w, r)
	return w
}

func makeKey(t *testing.T, srv *Server) (id, key string) {
	t.Helper()
	w := asDevice(srv, "POST", "/devices/keys", "pw", "mac")
	var out struct{ ID, Key string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID == "" || !strings.HasPrefix(out.Key, "lcs-") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return out.ID, out.Key
}

func wantCode(t *testing.T, what string, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Errorf("%s: %d, want %d: %s", what, w.Code, code, w.Body)
	}
}

func keyIDs(t *testing.T, srv *Server) map[string]string {
	t.Helper()
	var out struct {
		Devices []struct {
			ID    string
			KeyID string `json:"key_id"`
		}
	}
	w := asDevice(srv, "GET", "/devices/seen", "pw", "mac")
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, d := range out.Devices {
		m[d.ID] = d.KeyID
	}
	return m
}

// Task 843: removing one device stops only that device.
func TestRemovingADeviceStopsOnlyThatOne(t *testing.T) {
	srv := keyServer(t)
	_, a := makeKey(t, srv)
	_, b := makeKey(t, srv)
	wantCode(t, "a's key", asDevice(srv, "GET", "/library", a, "ipad"), 200)
	wantCode(t, "b's key", asDevice(srv, "GET", "/library", b, "iphone"), 200)
	wantCode(t, "the password", asDevice(srv, "GET", "/library", "pw", "old-ipad"), 200)

	ids := keyIDs(t, srv)
	if ids["ipad"] == "" || ids["iphone"] == "" || ids["ipad"] == ids["iphone"] {
		t.Fatalf("keys: %v", ids)
	}
	if id, there := ids["old-ipad"]; !there || id != "" {
		t.Fatalf("a device with the password: %q %v", id, there)
	}
	wantCode(t, "remove", asDevice(srv, "DELETE", "/devices/keys/"+ids["ipad"], "pw", "mac"), 204)
	wantCode(t, "a after that", asDevice(srv, "GET", "/library", a, "ipad"), 401)
	wantCode(t, "b after that", asDevice(srv, "GET", "/library", b, "iphone"), 200)
	wantCode(t, "the password after that", asDevice(srv, "GET", "/library", "pw", "old-ipad"), 200)
	if _, there := keyIDs(t, srv)["ipad"]; there {
		t.Error("the removed device is still listed")
	}
	wantCode(t, "removing it twice", asDevice(srv, "DELETE", "/devices/keys/"+ids["ipad"], "pw", "mac"), 404)

	// It goes on asking. That neither makes it wait nor looks like someone guessing.
	srv.guesses.note = func(*http.Request, string, bool, time.Time) { t.Error("counted as a wrong password") }
	for range 30 {
		wantCode(t, "a again", asDevice(srv, "GET", "/library", a, "ipad"), 401)
	}
	wantCode(t, "b at the same address", asDevice(srv, "GET", "/library", b, "iphone"), 200)
}

func TestDeviceKeysOutliveARestart(t *testing.T) {
	srv := keyServer(t)
	_, a := makeKey(t, srv)
	_, b := makeKey(t, srv)
	asDevice(srv, "GET", "/library", a, "ipad")
	asDevice(srv, "GET", "/library", b, "iphone")
	asDevice(srv, "DELETE", "/devices/keys/"+keyIDs(t, srv)["ipad"], "pw", "mac")

	file, err := os.ReadFile(srv.deviceKeys.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), strings.TrimPrefix(b, "lcs-")) {
		t.Error("the file holds a key itself")
	}
	if fi, _ := os.Stat(srv.deviceKeys.path); fi.Mode().Perm() != 0o600 {
		t.Errorf("others can read it: %v", fi.Mode())
	}
	if err := srv.UseDeviceKeys(srv.deviceKeys.path); err != nil {
		t.Fatal(err)
	}
	srv.deviceKeys.now = func() time.Time { return time.Now().Add(1000 * time.Hour) }
	wantCode(t, "the one that stays", asDevice(srv, "GET", "/library", b, "iphone"), 200)
	wantCode(t, "the one removed", asDevice(srv, "GET", "/library", a, "ipad"), 401)
}

func TestAKeyIsForOneDevice(t *testing.T) {
	srv := keyServer(t)
	_, key := makeKey(t, srv)
	// Covers and downloads don't all say which device asks.
	wantCode(t, "without an id", asDevice(srv, "GET", "/library", key, ""), 200)
	wantCode(t, "the device", asDevice(srv, "GET", "/library", key, "ipad"), 200)
	wantCode(t, "without an id again", asDevice(srv, "GET", "/library", key, ""), 200)
	wantCode(t, "another device", asDevice(srv, "GET", "/library", key, "other"), 401)
	wantCode(t, "the device still", asDevice(srv, "GET", "/library", key, "ipad"), 200)
}

func TestAKeyNobodyUsedEnds(t *testing.T) {
	srv := keyServer(t)
	_, late := makeKey(t, srv)
	_, used := makeKey(t, srv)
	asDevice(srv, "GET", "/library", used, "ipad")
	srv.deviceKeys.now = func() time.Time { return time.Now().Add(keyWaits + time.Minute) }
	wantCode(t, "too late", asDevice(srv, "GET", "/library", late, "iphone"), 401)
	wantCode(t, "used in time", asDevice(srv, "GET", "/library", used, "ipad"), 200)
	makeKey(t, srv)
	if n := len(srv.deviceKeys.keys); n != 2 {
		t.Errorf("%d keys kept, want 2", n)
	}
}

// A lost iPad can't make itself another key, nor shut others out.
func TestAKeyCantManageKeys(t *testing.T) {
	srv := keyServer(t)
	_, key := makeKey(t, srv)
	id, _ := makeKey(t, srv)
	wantCode(t, "make", asDevice(srv, "POST", "/devices/keys", key, "ipad"), 403)
	wantCode(t, "remove", asDevice(srv, "DELETE", "/devices/keys/"+id, key, "ipad"), 403)
	srv.GuestPassword = "guest"
	wantCode(t, "a guest", asDevice(srv, "POST", "/devices/keys", "guest", "friend"), 405)
}

// A device that scanned twice has two keys, and removing it means both.
func TestRemovingADeviceThatScannedTwice(t *testing.T) {
	srv := keyServer(t)
	_, first := makeKey(t, srv)
	_, second := makeKey(t, srv)
	asDevice(srv, "GET", "/library", first, "ipad")
	asDevice(srv, "GET", "/library", second, "ipad")
	asDevice(srv, "DELETE", "/devices/keys/"+keyIDs(t, srv)["ipad"], "pw", "mac")
	wantCode(t, "the first", asDevice(srv, "GET", "/library", first, "ipad"), 401)
	wantCode(t, "the second", asDevice(srv, "GET", "/library", second, "ipad"), 401)
}

func TestADamagedKeyFileDoesntStopTheServer(t *testing.T) {
	srv := keyServer(t)
	path := filepath.Join(t.TempDir(), "device_keys.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.UseDeviceKeys(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".damaged"); err != nil {
		t.Error("it isn't kept:", err)
	}
	_, key := makeKey(t, srv)
	wantCode(t, "a new key", asDevice(srv, "GET", "/library", key, "ipad"), 200)
}

func TestNoKeysWithoutAPassword(t *testing.T) {
	srv := keyServer(t)
	srv.AuthOff = true
	wantCode(t, "make", asDevice(srv, "POST", "/devices/keys", "", "mac"), 409)
}

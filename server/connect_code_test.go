package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func makeDigits(t *testing.T, srv *Server) string {
	t.Helper()
	w := asDevice(srv, "POST", "/devices/code", "pw", "mac")
	wantCode(t, "make", w, 200)
	var out struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Code) != 6 {
		t.Fatalf("%v %s", err, w.Body)
	}
	return out.Code
}

// typeDigits is a stranger at the page: no password, and an address of its own.
func typeDigits(srv *Server, code, from string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/connect", strings.NewReader(`{"code":"`+code+`"}`))
	r.RemoteAddr = from + ":4000"
	w := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(w, r)
	return w
}

// other is digits that aren't code, n of them different.
func other(code string, n int) string {
	var c int
	fmt.Sscan(strings.TrimLeft(code, "0")+" ", &c)
	return fmt.Sprintf("%06d", (c+n+1)%1_000_000)
}

func codeState(t *testing.T, srv *Server) string {
	t.Helper()
	var out struct {
		State string `json:"state"`
	}
	w := asDevice(srv, "GET", "/devices/code", "pw", "mac")
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.State
}

func TestSixDigitsLetOneDeviceIn(t *testing.T) {
	srv := keyServer(t)
	if got := codeState(t, srv); got != codeNone {
		t.Error(got)
	}
	wantCode(t, "before there is a code", typeDigits(srv, "000000", "10.0.0.2"), 403)
	code := makeDigits(t, srv)
	if got := codeState(t, srv); got != codeWaiting {
		t.Error(got)
	}
	w := typeDigits(srv, code[:3]+" "+code[3:], "10.0.0.2") // as it is shown
	wantCode(t, "the code", w, 200)
	var out struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "the key", asDevice(srv, "GET", "/library", out.Key, "ipad"), 200)
	wantCode(t, "another device with it", asDevice(srv, "GET", "/library", out.Key, "other"), 401)
	wantCode(t, "the code again", typeDigits(srv, code, "10.0.0.2"), 403)
	if got := codeState(t, srv); got != codeUsed {
		t.Error(got)
	}
	// The digits are never a password themselves.
	wantCode(t, "as a password", asDevice(srv, "GET", "/library", code, "ipad"), 401)
	wantCode(t, "a new one as a password", asDevice(srv, "GET", "/library", makeDigits(t, srv), "ipad"), 401)
}

func TestSixDigitsRunOut(t *testing.T) {
	srv := keyServer(t)
	now := time.Now()
	srv.connectCode.now = func() time.Time { return now }
	code := makeDigits(t, srv)
	now = now.Add(connectCodeStays)
	wantCode(t, "after five minutes", typeDigits(srv, code, "10.0.0.2"), 403)
	if got := codeState(t, srv); got != codeExpired {
		t.Error(got)
	}
	code = makeDigits(t, srv)
	now = now.Add(connectCodeStays - time.Second)
	wantCode(t, "just in time", typeDigits(srv, code, "10.0.0.2"), 200)

	old := makeDigits(t, srv)
	code = makeDigits(t, srv)
	if old != code {
		wantCode(t, "one that was replaced", typeDigits(srv, old, "10.0.0.2"), 403)
	}
	wantCode(t, "the newest", typeDigits(srv, code, "10.0.0.2"), 200)

	code = makeDigits(t, srv)
	wantCode(t, "taken back", asDevice(srv, "DELETE", "/devices/code", "pw", "mac"), 204)
	wantCode(t, "after that", typeDigits(srv, code, "10.0.0.2"), 403)
}

// Five wrong ones end it, from however many addresses they come.
func TestSixDigitsCantBeGuessed(t *testing.T) {
	srv := keyServer(t)
	code := makeDigits(t, srv)
	for i := range connectTries - 1 {
		wantCode(t, "a wrong one", typeDigits(srv, other(code, i), fmt.Sprintf("10.0.0.%d", i+2)), 403)
	}
	wantCode(t, "no guesses", typeDigits(srv, "12345", "10.0.0.9"), 400)
	wantCode(t, "no guesses", typeDigits(srv, "abcdef", "10.0.0.9"), 400)
	if got := codeState(t, srv); got != codeWaiting {
		t.Fatal(got)
	}
	wantCode(t, "the fifth", typeDigits(srv, other(code, 9), "10.0.0.20"), 403)
	wantCode(t, "the right one, too late", typeDigits(srv, code, "10.0.0.21"), 403)
	if got := codeState(t, srv); got != codeGuessed {
		t.Error(got)
	}
}

// Many at once get no more tries than one after another, and only one key.
func TestSixDigitsAtOnce(t *testing.T) {
	srv := keyServer(t)
	code := makeDigits(t, srv)
	var looked, in atomic.Int64
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			if w := typeDigits(srv, other(code, i), "10.0.0.2"); strings.Contains(w.Body.String(), "That isn't the code") {
				looked.Add(1)
			}
		})
	}
	wg.Wait()
	if n := looked.Load(); n != connectTries-1 {
		t.Errorf("%d wrong codes were looked at and left the code alive, want %d", n, connectTries-1)
	}
	wantCode(t, "the right one, too late", typeDigits(srv, code, "10.0.0.2"), 403)

	code = makeDigits(t, srv)
	for range 50 {
		wg.Go(func() {
			if typeDigits(srv, code, "10.0.0.2").Code == 200 {
				in.Add(1)
			}
		})
	}
	wg.Wait()
	if n := in.Load(); n != 1 {
		t.Errorf("the code gave %d keys", n)
	}
}

// Only someone with the password makes one, and no web page of another site
// sends one.
func TestWhoMakesAndSendsSixDigits(t *testing.T) {
	srv := keyServer(t)
	srv.GuestPassword = "guest"
	_, key := makeKey(t, srv)
	wantCode(t, "connect", asDevice(srv, "GET", "/library", key, "ipad"), 200)
	for _, path := range []string{"/devices/code", "/devices/scan-code"} {
		wantCode(t, "a device", asDevice(srv, "POST", path, key, "ipad"), 403)
		wantCode(t, "a guest", asDevice(srv, "POST", path, "guest", "friend"), 405)
		wantCode(t, "a stranger", asDevice(srv, "POST", path, "", "friend"), 401)
	}
	wantCode(t, "a device looks", asDevice(srv, "GET", "/devices/code", key, "ipad"), 403)
	wantCode(t, "a guest looks", asDevice(srv, "GET", "/devices/code", "guest", "friend"), 403)

	code := makeDigits(t, srv)
	r := httptest.NewRequest("POST", "/connect", strings.NewReader(`{"code":"`+code+`"}`))
	r.Header.Set("Origin", "http://elsewhere.example")
	w := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(w, r)
	wantCode(t, "another site's page", w, 403)
	if got := codeState(t, srv); got != codeWaiting {
		t.Error("it used the code up")
	}
	// The page itself is for anyone, and nothing else is.
	for path, want := range map[string]int{"/connect": 200, "/connect/": 401, "/connect/x": 401, "/devices/code": 401} {
		w := httptest.NewRecorder()
		srv.NewRouter().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		wantCode(t, path, w, want)
	}
}

func TestSixDigitsAreNotLogged(t *testing.T) {
	var said bytes.Buffer
	log.SetOutput(&said)
	defer log.SetOutput(os.Stderr)
	srv := keyServer(t)
	code := makeDigits(t, srv)
	typeDigits(srv, other(code, 0), "10.0.0.2")
	w := typeDigits(srv, code, "10.0.0.2")
	var out struct {
		Key string `json:"key"`
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	if out.Key == "" || strings.Contains(said.String(), code) || strings.Contains(said.String(), out.Key) {
		t.Errorf("the log says %s", said.String())
	}
	if !strings.Contains(said.String(), "a six digit code was used") {
		t.Error("the log doesn't say that a code was used")
	}
}

func TestSixDigitsWithoutAPassword(t *testing.T) {
	srv := keyServer(t)
	srv.AuthOff = true
	wantCode(t, "make", asDevice(srv, "POST", "/devices/code", "", "mac"), 409)
	wantCode(t, "use", typeDigits(srv, "123456", "10.0.0.2"), 409)
	w := askScanCode(srv, "", "192.168.1.5:8081")
	wantCode(t, "the address alone", w, 200)
	if !strings.Contains(w.Body.String(), `"address":"http://192.168.1.5:8081"`) || strings.Contains(w.Body.String(), "expires_at") {
		t.Error(w.Body.String())
	}
}

func askScanCode(srv *Server, pass, url string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"url": url})
	r := httptest.NewRequest("POST", "/devices/scan-code", bytes.NewReader(body))
	if pass != "" {
		r.SetBasicAuth("x", pass)
	}
	w := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(w, r)
	return w
}

func TestScanCodeOnThePage(t *testing.T) {
	srv := keyServer(t)
	for typed, want := range map[string]string{
		"192.168.1.5:8081":              "http://192.168.1.5:8081",
		" https://comics.example.com/ ": "https://comics.example.com",
		"http://nas.local:8081/_admin/": "http://nas.local:8081",
		"http://[fd00::5]:8081":         "http://[fd00::5]:8081",
	} {
		w := askScanCode(srv, "pw", typed)
		wantCode(t, typed, w, 200)
		var out struct{ Address, SVG string }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Address != want || !strings.HasPrefix(out.SVG, "<svg") {
			t.Errorf("%s: %v %+v", typed, err, out)
		}
		if strings.Contains(w.Body.String(), "lcs-") {
			t.Error("the key is beside the picture")
		}
	}
	before := len(srv.deviceKeys.keys)
	for _, typed := range []string{"", "http://", "localhost:8081", "127.0.0.1", "ftp://x", "http://me:pw@x", "http://a b"} {
		wantCode(t, typed, askScanCode(srv, "pw", typed), 400)
	}
	if len(srv.deviceKeys.keys) != before {
		t.Error("a wrong address made a key")
	}
}

func TestStatusPageOffersTheCodeToItsOwner(t *testing.T) {
	srv := keyServer(t)
	srv.GuestPassword = "guest"
	_, key := makeKey(t, srv)
	if b := asDevice(srv, "GET", "/", "pw", "mac").Body.String(); !strings.Contains(b, `id="show-code"`) || !strings.Contains(b, `id="digits"`) {
		t.Error("the owner gets no code")
	}
	for who, pass := range map[string]string{"a guest": "guest", "a device": key} {
		if b := asDevice(srv, "GET", "/", pass, who).Body.String(); strings.Contains(b, `id="show-code"`) || !strings.Contains(b, "LCS") {
			t.Errorf("%s is offered the code", who)
		}
	}
}

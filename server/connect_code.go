package server

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"
)

// Two ways to give a device its key (device_keys.go) besides the Mac app's scan
// code. One is that same code on LCS's own page, for a server without the app.
// The other is six digits, for a device that can't scan: whoever has the password
// makes them, and they are typed on the page /connect, which gives the key.
//
// Six digits are easy to guess, so there is one code at a time, it works once and
// for connectCodeStays, and connectTries wrong ones, whoever sent them, end it. A
// stranger's chance is then 5 in a million for each code someone makes, and no
// more without one. That a stranger can use the tries up is the price: the next
// code is a press away. It is in memory only, and never logged.

const connectTries = 5

// connectCodeStays is how long six digits work.
const connectCodeStays = 5 * time.Minute

type connectCode struct {
	mu    sync.Mutex
	now   func() time.Time // nil: time.Now; for tests
	code  string           // "" when none works
	made  time.Time
	wrong int
	ended string // why it no longer works: codeUsed, codeGuessed or ""
}

// The states of a code, as GET /devices/code tells them.
const (
	codeNone    = "none"
	codeWaiting = "waiting"
	codeUsed    = "used"
	codeGuessed = "too_many_tries"
	codeExpired = "expired"
)

func (c *connectCode) time() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// make replaces the code there was.
func (c *connectCode) make() (code string, until time.Time) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(err) // rand.Reader never fails
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.code, c.made, c.wrong, c.ended = fmt.Sprintf("%06d", n), c.time(), 0, ""
	return c.code, c.made.Add(connectCodeStays)
}

func (c *connectCode) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.code, c.made, c.ended = "", time.Time{}, ""
}

func (c *connectCode) state() (state string, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stateLocked(), c.made.Add(connectCodeStays)
}

func (c *connectCode) stateLocked() string {
	switch {
	case c.ended != "":
		return c.ended
	case c.code == "":
		return codeNone
	case !c.time().Before(c.made.Add(connectCodeStays)):
		return codeExpired
	}
	return codeWaiting
}

// use takes the code away when typed is it. state is what it was before; left is
// how many wrong ones are still allowed.
func (c *connectCode) use(typed string) (ok bool, state string, left int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state = c.stateLocked(); state != codeWaiting {
		return false, state, 0
	}
	if subtle.ConstantTimeCompare([]byte(typed), []byte(c.code)) == 1 {
		c.code, c.ended = "", codeUsed
		return true, state, 0
	}
	c.wrong++
	if left = connectTries - c.wrong; left <= 0 {
		c.code, c.ended = "", codeGuessed
		log.Printf("devices: %d wrong codes, so the six digit code no longer works", connectTries)
	}
	return false, state, left
}

// HandleMakeConnectCode makes six digits that let one device in.
func (s *Server) HandleMakeConnectCode(w http.ResponseWriter, r *http.Request) {
	if !s.mayManageKeys(w, r) {
		return
	}
	code, until := s.connectCode.make()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"code": code, "expires_at": until.UTC().Format(time.RFC3339)})
}

// HandleConnectCodeState says what became of the last one, never which it is.
func (s *Server) HandleConnectCodeState(w http.ResponseWriter, r *http.Request) {
	if !s.mayManageKeys(w, r) {
		return
	}
	state, until := s.connectCode.state()
	out := map[string]any{"state": state}
	if state == codeWaiting {
		out["expires_at"] = until.UTC().Format(time.RFC3339)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// HandleDropConnectCode ends it early, when it is no longer shown.
func (s *Server) HandleDropConnectCode(w http.ResponseWriter, r *http.Request) {
	if !s.mayManageKeys(w, r) {
		return
	}
	s.connectCode.drop()
	w.WriteHeader(http.StatusNoContent)
}

//go:embed connect.html
var connectHTML string

var connectPage = []byte(webPage(connectHTML))

// connectPath needs no password, like /healthz and the welcome page.
const connectPath = "/connect"

// HandleConnectPage is where the six digits are typed. Anyone can open it.
func (s *Server) HandleConnectPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(connectPage)
}

// HandleConnect gives a key for the six digits. It is the only request that
// does something without a password.
func (s *Server) HandleConnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.AuthOff {
		writeJSONError(w, http.StatusConflict, "This server has no password. Add it in SpinRack with its address alone.")
		return
	}
	if s.deviceKeys == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "LCS can't let devices in with a code right now. Use the password.")
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Type the six digits LCS shows.")
		return
	}
	typed := strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, req.Code)
	if len(typed) != 6 || strings.Trim(typed, "0123456789") != "" {
		writeJSONError(w, http.StatusBadRequest, "Type the six digits LCS shows.") // no guess
		return
	}
	ok, state, left := s.connectCode.use(typed)
	if !ok {
		writeJSONError(w, http.StatusForbidden, codeRefused(state, left))
		return
	}
	key, e, err := s.deviceKeys.add()
	if errors.Is(err, errTooManyKeys) {
		writeJSONError(w, http.StatusConflict, "There are too many devices. Remove one first.")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	log.Print("devices: a six digit code was used")
	writeJSON(w, map[string]any{"key": key, "expires_at": e.Made.Add(keyWaits).UTC().Format(time.RFC3339)})
}

func codeRefused(state string, left int) string {
	switch {
	case state == codeUsed:
		return "That code was used already. Make a new one in LCS."
	case state == codeGuessed, state == codeWaiting && left <= 0:
		return "Too many wrong codes. Make a new one in LCS."
	case state == codeExpired:
		return "That code is too old. Make a new one in LCS."
	case state == codeNone:
		return "LCS shows no code right now. Make one in LCS first."
	case left == 1:
		return "That isn't the code. One more try."
	}
	return fmt.Sprintf("That isn't the code. %d more tries.", left)
}

// HandleScanCode draws the code that SpinRack scans, as the Mac app does: the
// address, and a key for one device. Without a password it is the address alone.
func (s *Server) HandleScanCode(w http.ResponseWriter, r *http.Request) {
	if !s.AuthOff && !s.mayManageKeys(w, r) {
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Type the address of this server.")
		return
	}
	address, err := typedAddress(req.URL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	text, out := address, map[string]any{"address": address}
	if !s.AuthOff {
		key, e, err := s.deviceKeys.add()
		if errors.Is(err, errTooManyKeys) {
			writeJSONError(w, http.StatusConflict, "There are too many devices. Remove one first.")
			return
		}
		if err != nil {
			writeInternalError(w, err)
			return
		}
		text = "lcs://connect?" + url.Values{"url": {address}, "password": {key}}.Encode()
		out["expires_at"] = e.Made.Add(keyWaits).UTC().Format(time.RFC3339)
	}
	if out["svg"], err = drawCode(text); err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// typedAddress is the address a device will use, tidied.
func typedAddress(typed string) (string, error) {
	typed = strings.TrimSpace(typed)
	if !strings.Contains(typed, "://") {
		typed = "http://" + typed
	}
	u, err := url.Parse(typed)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(typed) > 300 ||
		strings.ContainsAny(u.Hostname(), " '\"<>") {
		return "", errors.New("That isn't an address. It looks like http://192.168.1.5:8081.")
	}
	if onlyThisComputer(u.Hostname()) {
		return "", errors.New("That address only works on this computer. Use the one your network settings show.")
	}
	return u.Scheme + "://" + u.Host, nil
}

// drawCode is a QR code as an SVG picture.
func drawCode(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const edge = 4 // the white around it that scanners need
	var b strings.Builder
	size := code.Size + 2*edge
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path d="`, size, size, size, size)
	for y := range code.Size {
		for x := 0; x < code.Size; x++ {
			from := x
			for x < code.Size && code.Black(x, y) {
				x++
			}
			if x > from {
				fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", from+edge, y+edge, x-from, x-from)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

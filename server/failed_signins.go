package server

import (
	_ "embed"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// noteWrong is told of wrong passwords by the guessGuard. That a device has the
// right one after all, touchSeen notes.
func (s *Server) noteWrong(r *http.Request, addr string, another bool, at time.Time) {
	if s.Store == nil {
		return
	}
	device, key := deviceName(r), deviceKey(r)
	s.aside(func() {
		if err := s.Store.NoteWrongPassword(addr, device, key, another, at); err != nil {
			log.Printf("auth: noting a wrong password from %s: %v", addr, err)
		}
	})
}

// deviceKey tells two devices at one address apart, as well as that goes.
func deviceKey(r *http.Request) string {
	key := r.Header.Get("X-Device-ID")
	if key == "" {
		key = "ua:" + r.UserAgent()
	}
	return key[:min(len(key), 200)]
}

// deviceName is what to call the device a request came from. A stranger can put
// anything here, and it is shown to the owner: a short line, no more.
func deviceName(r *http.Request) string {
	if name := r.Header.Get("X-Device-Name"); name != "" {
		return shortLine(name, 40)
	}
	ua := r.UserAgent()
	switch {
	case ua == "":
		return ""
	case strings.HasPrefix(ua, "Mozilla/"):
		return "a web browser"
	case strings.HasPrefix(ua, "KOReader"):
		return "KOReader"
	case strings.HasPrefix(ua, "Dart/"):
		return "SpinRack"
	}
	return shortLine(ua, 40)
}

func shortLine(s string, most int) string {
	line := []rune(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
	return strings.TrimSpace(string(line[:min(len(line), most)]))
}

//go:embed signin_help.html
var signInHelpHTML string

var signInHelp = []byte(webPage(signInHelpHTML))

// refuse answers a request without the right password. A person who closes the
// browser's password box sees what is sent with it, so a browser gets a page
// that says where the password is. Apps get the word they always got.
func refuse(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", `Basic realm="LCS", charset="UTF-8"`)
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write(signInHelp)
		return
	}
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

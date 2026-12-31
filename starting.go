package main

import (
	"io"
	"net"
	"net/http"
	"time"
)

// answerStarting tells whoever asks that the server is starting, from the moment
// it has its port until it is ready: an update of a large library can take a
// while. Call what it returns before anything else accepts from l.
func answerStarting(l net.Listener) (ready func()) {
	h := &http.Server{ReadTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "2")
		w.Header().Set("Connection", "close") // the next question is for the real server
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, `{"error":"LCS is starting. Try again in a moment."}`+"\n")
	})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Serve(leaveOpen{l})
	}()
	return func() {
		// It waits for a next one to answer, and a deadline is how to get it out of
		// there with the port kept.
		dl := l.(*net.TCPListener)
		dl.SetDeadline(time.Now())
		h.Close()
		<-done
		dl.SetDeadline(time.Time{})
	}
}

// leaveOpen is a listener that its server can't close.
type leaveOpen struct{ net.Listener }

func (leaveOpen) Close() error { return nil }

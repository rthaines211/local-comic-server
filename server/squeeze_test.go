package server

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSqueeze(t *testing.T) {
	long := `{"a":"` + strings.Repeat("batman ", 2000) + `"}`
	send := func(typ, body string, parts int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if typ != "" {
				w.Header().Set("Content-Type", typ)
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.WriteHeader(http.StatusCreated)
			n := len(body)/parts + 1
			for len(body) > 0 {
				k := min(n, len(body))
				io.WriteString(w, body[:k])
				body = body[k:]
			}
		}
	}
	for _, c := range []struct {
		name, accept, typ, body string
		parts                   int
		squeezed                bool
	}{
		{"json", "gzip", "application/json", long, 1, true},
		{"in small parts", "gzip", "application/atom+xml;charset=utf-8", long, 900, true},
		{"no type", "br, gzip;q=0.5", "", "<html>" + long, 7, true},
		{"short", "gzip", "application/json", `{"ok":true}`, 1, false},
		{"empty", "gzip", "application/json", "", 1, false},
		{"not asked", "", "application/json", long, 1, false},
		{"refused", "gzip;q=0", "application/json", long, 1, false},
		{"picture", "gzip", "image/jpeg", long, 3, false},
		{"picture without a type", "gzip", "", "\x89PNG\x0D\x0A\x1A\x0A" + long, 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(squeeze(send(c.typ, c.body, c.parts)))
			defer srv.Close()
			req, _ := http.NewRequest("GET", srv.URL, nil)
			req.Header.Set("Accept-Encoding", c.accept) // set by hand, Go leaves the answer as it is
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var body io.Reader = resp.Body
			if got := resp.Header.Get("Content-Encoding") == "gzip"; got != c.squeezed {
				t.Fatalf("squeezed %v", got)
			}
			if c.squeezed {
				if body, err = gzip.NewReader(body); err != nil {
					t.Fatal(err)
				}
			}
			got, err := io.ReadAll(body)
			if err != nil || string(got) != c.body {
				t.Errorf("%d bytes came, %d sent, %v", len(got), len(c.body), err)
			}
			if resp.StatusCode != http.StatusCreated {
				t.Errorf("status %d", resp.StatusCode)
			}
			if typ := resp.Header.Get("Content-Type"); c.typ != "" && typ != c.typ || strings.Contains(typ, "gzip") {
				t.Errorf("type %q", typ)
			}
		})
	}
}

// An event must arrive when it happens, not when enough of them have.
func TestSqueezeLeavesStreamsAlone(t *testing.T) {
	more := make(chan bool)
	srv := httptest.NewServer(squeeze(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
			t.Error(err)
		}
		io.WriteString(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		<-more
	})))
	defer srv.Close()
	defer close(more)
	req, _ := http.NewRequest("GET", srv.URL, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b := make([]byte, 100)
	n, _ := resp.Body.Read(b)
	if string(b[:n]) != "data: 1\n\n" {
		t.Errorf("got %q", b[:n])
	}
}

func TestNotModifiedHasNoBody(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	squeeze(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keepFor(w, r, "x")
		w.WriteHeader(http.StatusNotModified)
	})).ServeHTTP(w, r)
	if w.Code != http.StatusNotModified || w.Body.Len() != 0 || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("%d %q %v", w.Code, w.Body, w.Header())
	}
}

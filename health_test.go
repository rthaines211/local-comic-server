package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHealthFollowsThePort(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, "said by "+r.URL.Path)
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port

	dir := t.TempDir()
	was := portNote
	portNote = filepath.Join(dir, "lcs-port")
	defer func() { portNote = was }()
	settings := filepath.Join(dir, "config.yaml")
	set := func(port int) {
		t.Helper()
		if err := os.WriteFile(settings, fmt.Appendf(nil, "port: %d\n", port), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ask := func() (string, error) {
		var out bytes.Buffer
		err := askHealth(settings, &out)
		return out.String(), err
	}

	set(port)
	if said, err := ask(); err != nil || said != "said by /healthz" {
		t.Fatalf("with the port in the settings: %q, %v", said, err)
	}
	// Settings changed while it runs, before the restart: it is still well.
	notePort(port)
	set(1)
	if _, err := ask(); err != nil {
		t.Fatalf("with settings changed since the start: %v", err)
	}
	status = http.StatusServiceUnavailable
	if _, err := ask(); err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "said by") {
		t.Fatalf("a server that isn't well: %v", err)
	}
	os.Remove(portNote)
	if _, err := ask(); err == nil {
		t.Fatal("nobody answers on port 1, and it says all is well")
	}
}

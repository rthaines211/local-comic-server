package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/config"
)

// Docker asks this same program, started once more with -health, how the server
// is. So the question goes to the port someone chose, and not to 8081.

// portNote is where a server in a container writes the port it has. The settings
// can't tell: someone may have changed them since it started, or started it with
// another settings file than the image does.
var portNote = filepath.Join(os.TempDir(), "lcs-port")

func notePort(port int) {
	if err := os.WriteFile(portNote, []byte(strconv.Itoa(port)), 0o644); err != nil {
		log.Printf("health: %s can't be written, so Docker's check goes by the settings: %v", portNote, err)
	}
}

// askHealth asks the server on this computer how it is, and fails when it doesn't
// answer or isn't well.
func askHealth(configPath string, out io.Writer) error {
	var port int
	if b, err := os.ReadFile(portNote); err == nil {
		port, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if port == 0 {
		cfg, err := config.Load(configPath)
		if err != nil {
			return err
		}
		port = cfg.Port
	}
	// Docker gives up after five seconds, and says less about it.
	client := http.Client{Timeout: 4500 * time.Millisecond, Transport: &http.Transport{}} // no proxy
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	_, err = io.Copy(out, resp.Body)
	return err
}

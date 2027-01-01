//go:build windows

// lcs-tray is a trial of LCS on Windows: an icon by the clock that starts the
// server beside it, opens its page, stops it, and can start with Windows.
//
//	go build -ldflags "-H windowsgui" ./cmd/lcs-tray
//
// With -try it does what a person would, once, writes what came of it to
// tray-trial.txt and quits.
package main

import (
	_ "embed"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed lcs.ico
var icon []byte

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

var (
	dir     = flag.String("dir", filepath.Join(os.Getenv("LOCALAPPDATA"), "LCS"), "settings and library")
	address = flag.String("address", "http://127.0.0.1:8081", "the server's address")
	try     = flag.Bool("try", false, "click through the menu once, and quit")
)

// server is the running server: closing stdin asks it to stop, and so does this
// program's end, whatever ends it.
type server struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	stdin io.Closer
	gone  chan error
}

func (s *server) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd != nil {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(self), "lcs-server.exe"), "-config", filepath.Join(*dir, "config.yaml"))
	cmd.Env = append(os.Environ(), "LCS_TRAY=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	log, err := os.Create(filepath.Join(*dir, "server.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	s.cmd, s.stdin, s.gone = cmd, in, make(chan error, 1)
	go func() { s.gone <- cmd.Wait() }()
	return nil
}

func (s *server) stop() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil {
		return "wasn't running", nil
	}
	defer func() { s.cmd = nil }()
	s.stdin.Close()
	select {
	case err := <-s.gone:
		return "stopped by itself", err
	case <-time.After(5 * time.Second):
		return "had to be killed", s.cmd.Process.Kill()
	}
}

func answers() bool {
	c := http.Client{Timeout: time.Second}
	r, err := c.Get(*address + "/healthz")
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode == 200
}

func wait(want bool) error {
	for range 120 {
		if answers() == want {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("answers: %v, after 30 seconds", !want)
}

func startsWithWindows(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		return k.DeleteValue("LCS")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue("LCS", `"`+self+`"`)
}

func main() {
	flag.Parse()
	systray.Run(ready, nil)
}

func ready() {
	var s server
	systray.SetIcon(icon)
	systray.SetTooltip("LCS")
	state := systray.AddMenuItem("LCS: starting", "")
	state.Disable()
	open := systray.AddMenuItem("Open LCS", "Your library's page in the browser")
	toggle := systray.AddMenuItem("Stop", "")
	login := systray.AddMenuItemCheckbox("Start with Windows", "", false)
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit LCS", "Your iPad can't read until it is open again")

	show := func(running bool, err error) {
		switch {
		case err != nil:
			state.SetTitle("LCS: " + err.Error())
		case running:
			state.SetTitle("LCS: running")
			toggle.SetTitle("Stop")
		default:
			state.SetTitle("LCS: stopped")
			toggle.SetTitle("Start")
		}
	}
	running, last := false, ""
	start := func() error {
		err := s.start()
		if err == nil {
			err = wait(true)
		}
		running = err == nil
		show(running, err)
		return err
	}
	stop := func() (err error) {
		last, err = s.stop()
		running = false
		show(false, nil)
		return err
	}
	start()
	if *try {
		go click(open, toggle, login, quit, &last)
	}
	go func() {
		for {
			select {
			case <-open.ClickedCh:
				exec.Command("rundll32", "url.dll,FileProtocolHandler", *address).Start()
			case <-toggle.ClickedCh:
				if running {
					stop()
				} else {
					start()
				}
			case <-login.ClickedCh:
				on := !login.Checked()
				if startsWithWindows(on) == nil {
					if on {
						login.Check()
					} else {
						login.Uncheck()
					}
				}
			case <-quit.ClickedCh:
				stop()
				systray.Quit()
				return
			}
		}
	}()
}

// click is a person at the menu.
func click(open, toggle, login, quit *systray.MenuItem, last *string) {
	out, err := os.Create("tray-trial.txt")
	if err != nil {
		return
	}
	defer out.Close()
	step := func(name string, err error) { fmt.Fprintf(out, "%s: %v\n", name, err) }
	press := func(m *systray.MenuItem) { m.ClickedCh <- struct{}{}; time.Sleep(time.Second) }
	step("started", wait(true))
	press(open)
	press(login)
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err == nil {
		v, _, verr := k.GetStringValue("LCS")
		step("starts with Windows: "+v, verr)
		k.Close()
	}
	press(login)
	time.Sleep(6 * time.Second) // for a picture of the screen
	press(toggle)
	step("stopped", wait(false))
	step("how: "+*last, nil)
	press(toggle)
	step("started again", wait(true))
	out.Sync()
	press(quit)
}

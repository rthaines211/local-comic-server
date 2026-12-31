package main

import (
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// lookForParent returns once parent isn't this program's parent any more.
func lookForParent(parent int) {
	for parent > 1 && os.Getppid() == parent {
		time.Sleep(2 * time.Second)
	}
}

// appCrashed is whether the Mac app went away without having told this server to
// stop. Quitting tells it, always.
var appCrashed atomic.Bool

var reopened sync.Once

// openCommand is a var for tests.
var openCommand = "/usr/bin/open"

// reopenApp brings LCS back after a crash. The app says where it is
// (LCS_REOPEN), and doesn't when it was brought back a few times in a row. A
// test copy with a home of its own must not come up in the real one, so that goes
// along.
func reopenApp() {
	app := os.Getenv("LCS_REOPEN")
	if !appCrashed.Load() || !strings.HasSuffix(app, ".app") {
		return
	}
	reopened.Do(func() {
		log.Print("LCS closed unexpectedly, opening it again")
		if out, err := exec.Command(openCommand, reopenArgs(app)...).CombinedOutput(); err != nil {
			log.Printf("opening LCS again: %v: %s", err, out)
		}
	})
}

func reopenArgs(app string) []string {
	args := []string{"-g"}
	if home := os.Getenv("CFFIXED_USER_HOME"); home != "" {
		args = append(args, "--env", "HOME="+os.Getenv("HOME"), "--env", "CFFIXED_USER_HOME="+home)
	}
	return append(args, app, "--args", "--reopened")
}

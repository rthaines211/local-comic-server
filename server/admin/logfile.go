package admin

import (
	"io"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// Stderr is standard error for everything that logs. The LCS app gives the
// server a file for it, which grows for as long as LCS runs, and that can be
// months: KeepSmall says how large it may get.
var Stderr = &logFile{}

type logFile struct {
	mu    sync.Mutex
	path  string
	max   int64
	since int64 // bytes written since its size was looked at
}

// logFileMax is when the log starts again. What was in it stays as <log>.1, so
// the two take about twice this.
const logFileMax = 4 << 20

// KeepSmall has the file at path start again each time it is over the limit. It
// does nothing when standard error is something else.
func (l *logFile) KeepSmall(path string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.path, l.max = path, logFileMax
	l.trim()
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := os.Stderr.Write(p)
	if l.since += int64(n); l.path != "" && l.since > l.max/64 {
		l.trim()
	}
	return n, err
}

// trim copies and empties the file, and doesn't rename it: the app and this
// program both have it open.
func (l *logFile) trim() {
	l.since = 0
	fi, err := os.Stderr.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= l.max {
		return
	}
	at, err := os.Stat(l.path)
	if err != nil || !os.SameFile(fi, at) {
		return
	}
	// Written at a place of its own instead of at the end, it would go on where it
	// was, after a hole.
	if flags, err := unix.FcntlInt(os.Stderr.Fd(), unix.F_GETFL, 0); err != nil || flags&unix.O_APPEND == 0 {
		return
	}
	l.keepOld() // or not, on a full disk, which is no reason to let this grow
	os.Stderr.Truncate(0)
}

func (l *logFile) keepOld() {
	in, err := os.Open(l.path)
	if err != nil {
		return
	}
	defer in.Close()
	unfinished := l.path + ".1.unfinished"
	defer os.Remove(unfinished)
	out, err := os.OpenFile(unfinished, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, err = io.Copy(out, in)
	if out.Close() == nil && err == nil {
		os.Rename(unfinished, l.path+".1")
	}
}

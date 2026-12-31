package main

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// parentEnd returns once the program that started this one is no more. macOS
// tells: nothing wakes up to look.
func parentEnd() {
	parent := os.Getppid()
	kq, err := unix.Kqueue()
	if err == nil {
		defer unix.Close(kq)
		ask := unix.Kevent_t{Fflags: unix.NOTE_EXIT}
		unix.SetKevent(&ask, parent, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
		got := make([]unix.Kevent_t, 1)
		// A minute at a time, in case the word doesn't come.
		for wait := unix.NsecToTimespec(int64(time.Minute)); os.Getppid() == parent; {
			n, err := unix.Kevent(kq, []unix.Kevent_t{ask}, got, &wait)
			if err != nil && err != unix.EINTR {
				break
			}
			if n > 0 && got[0].Fflags&unix.NOTE_EXIT != 0 {
				return
			}
		}
	}
	lookForParent(parent)
}

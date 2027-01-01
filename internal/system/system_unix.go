//go:build unix

package system

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// DiskSpace is the space on the disk that dir is on, false when that can't be told.
func DiskSpace(dir string) (Space, bool) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return Space{}, false
	}
	size := int64(s.Bsize) // another type on a Mac than on Linux
	return Space{Total: int64(s.Blocks) * size, Free: int64(s.Bavail) * size}, true
}

// Place is the number of the disk that path is on, and the file's or folder's own
// number on it.
func Place(path string) (disk, file uint64, ok bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return uint64(st.Dev), uint64(st.Ino), true // Dev is int32 on macOS, uint64 on Linux
}

// Lock waits until no other program has f locked, and locks it. Closing f unlocks it.
func Lock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

// Appends reports whether all that is written to f goes to its end, also after
// the file was made shorter.
func Appends(f *os.File) bool {
	flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	return err == nil && flags&unix.O_APPEND != 0
}

// SameOwner gives the file fresh the owner of old, and reports whether it has it.
func SameOwner(old, fresh os.FileInfo, path string) bool {
	a, ok := old.Sys().(*syscall.Stat_t)
	b, ok2 := fresh.Sys().(*syscall.Stat_t)
	if !ok || !ok2 || a.Uid == b.Uid && a.Gid == b.Gid {
		return true
	}
	return os.Chown(path, int(a.Uid), int(a.Gid)) == nil || a.Uid == b.Uid // the group matters less: it can't read 0600
}

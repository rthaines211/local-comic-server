package system

import (
	"os"

	"golang.org/x/sys/windows"
)

// DiskSpace is the space on the disk that dir is on, false when that can't be told.
func DiskSpace(dir string) (Space, bool) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return Space{}, false
	}
	var free, total, empty uint64
	if windows.GetDiskFreeSpaceEx(p, &free, &total, &empty) != nil {
		return Space{}, false
	}
	return Space{Total: int64(total), Free: int64(free)}, true
}

// Place is the number of the disk that path is on, and the file's or folder's own
// number on it.
func Place(path string) (disk, file uint64, ok bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, false
	}
	// No right to read is asked for, and the last flag is what opens a folder.
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, 0, false
	}
	defer windows.CloseHandle(h)
	var i windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &i) != nil {
		return 0, 0, false
	}
	return uint64(i.VolumeSerialNumber), uint64(i.FileIndexHigh)<<32 | uint64(i.FileIndexLow), true
}

// Lock waits until no other program has f locked, and locks it. Closing f unlocks it.
func Lock(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped))
}

// Appends reports whether all that is written to f goes to its end, also after
// the file was made shorter. Windows doesn't tell.
func Appends(*os.File) bool { return false }

// SameOwner gives the file fresh the owner of old, and reports whether it has it.
// A new file on Windows has the rights of its folder, as the old one did.
func SameOwner(_, _ os.FileInfo, _ string) bool { return true }

//go:build darwin && cgo

package incloud

/*
#include <errno.h>
#include <sys/resource.h>

static int lcs_download(int scope, int policy) {
	return setiopolicy_np(IOPOL_TYPE_VFS_MATERIALIZE_DATALESS_FILES, scope, policy) ? errno : 0;
}
static int lcs_nothing(void) { return lcs_download(IOPOL_SCOPE_PROCESS, IOPOL_MATERIALIZE_DATALESS_FILES_OFF); }
static int lcs_this_thread(int on) {
	return lcs_download(IOPOL_SCOPE_THREAD, on ? IOPOL_MATERIALIZE_DATALESS_FILES_ON : IOPOL_MATERIALIZE_DATALESS_FILES_DEFAULT);
}
*/
import "C"

import (
	"errors"
	"runtime"
	"syscall"
)

// DownloadNothing has macOS refuse to read a file that is only in the cloud,
// from here on and for all of this program but Fetch and ReadDir.
func DownloadNothing() error {
	if n := C.lcs_nothing(); n != 0 {
		return syscall.Errno(n)
	}
	return nil
}

func refused(err error) bool { return errors.Is(err, syscall.EDEADLK) }

// allowed runs do where macOS may download what it reads.
func allowed(do func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if n := C.lcs_this_thread(1); n != 0 {
		return syscall.Errno(n)
	}
	defer C.lcs_this_thread(0)
	return do()
}

//go:build darwin && cgo

package macbridge

/*
#cgo LDFLAGS: -framework CoreFoundation -framework IOKit
#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/ps/IOPowerSources.h>
#include <IOKit/ps/IOPSKeys.h>
#include <stdlib.h>
#include <sys/mount.h>
#include <sys/param.h>

static int lcs_on_battery(void) {
	CFTypeRef info = IOPSCopyPowerSourcesInfo();
	if (!info) return 0;
	CFStringRef from = IOPSGetProvidingPowerSourceType(info);
	int battery = from && CFStringCompare(from, CFSTR(kIOPSBatteryPowerValue), 0) == kCFCompareEqualTo;
	CFRelease(info);
	return battery;
}

// 0, or what went wrong.
static int lcs_leave_out_of_backups(const char *path, long len) {
	CFURLRef url = CFURLCreateFromFileSystemRepresentation(NULL, (const UInt8 *)path, len, true);
	if (!url) return 1;
	Boolean ok = CFURLSetResourcePropertyForKey(url, kCFURLIsExcludedFromBackupKey, kCFBooleanTrue, NULL);
	CFRelease(url);
	return ok ? 0 : 1;
}

static int lcs_own_disk(const char *path) {
	struct statfs s;
	return statfs(path, &s) == 0 && (s.f_flags & MNT_LOCAL);
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// OnBattery reports whether this Mac runs on its battery now.
func OnBattery() bool { return C.lcs_on_battery() != 0 }

// LeaveOutOfBackups has Time Machine skip the folder at path, for good.
func LeaveOutOfBackups(path string) error {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	if C.lcs_leave_out_of_backups(p, C.long(len(path))) != 0 {
		return fmt.Errorf("macbridge: Time Machine can't be told to skip %s", path)
	}
	return nil
}

// OwnDisk reports whether path is on a disk of this Mac, inside it or plugged in,
// and not on another computer's.
func OwnDisk(path string) bool {
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	return C.lcs_own_disk(p) != 0
}

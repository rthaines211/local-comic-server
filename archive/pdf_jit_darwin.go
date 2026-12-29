//go:build darwin && cgo

package archive

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdint.h>
#include <sys/types.h>
#include <unistd.h>

int csops(pid_t pid, unsigned int ops, void *useraddr, size_t usersize);

static int jitAllowed(void) {
	uint32_t flags = 0;
	if (csops(getpid(), 0, &flags, sizeof flags) != 0) return 0; // CS_OPS_STATUS
	if (!(flags & 0x10000)) return 1;                            // CS_RUNTIME
	SecTaskRef task = SecTaskCreateFromSelf(NULL);
	if (!task) return 0;
	CFTypeRef v = SecTaskCopyValueForEntitlement(task,
		CFSTR("com.apple.security.cs.allow-unsigned-executable-memory"), NULL);
	int ok = v && CFGetTypeID(v) == CFBooleanGetTypeID() && CFBooleanGetValue(v);
	if (v) CFRelease(v);
	CFRelease(task);
	return ok;
}
*/
import "C"

// pdfJITAllowed reports whether this process may run machine code it wrote
// itself. Under the hardened runtime (LCS's helper) that takes an entitlement,
// and without it macOS kills the process when the code runs, not when wazero
// tries the memory out: so ask first, and take any doubt as a no.
func pdfJITAllowed() bool { return C.jitAllowed() != 0 }

//go:build darwin && cgo

package macbridge

/*
#cgo LDFLAGS: -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <limits.h>
#include <stdlib.h>
#include <string.h>

static CFURLRef lcs_url(const char *path, long len) {
	return CFURLCreateFromFileSystemRepresentation(NULL, (const UInt8 *)path, len, false);
}

static char *lcs_why(CFErrorRef e) {
	char *b = calloc(1, 1024);
	CFStringRef s = e ? CFErrorCopyDescription(e) : NULL;
	if (!s || !CFStringGetCString(s, b, 1024, kCFStringEncodingUTF8)) strcpy(b, "unknown error");
	if (s) CFRelease(s);
	if (e) CFRelease(e);
	return b;
}

// Where the alias file at path leads, or NULL and *err. It asks nobody
// anything and connects no drive. The caller frees both.
static char *lcs_resolve_alias(const char *path, long len, char **err) {
	CFErrorRef e = NULL;
	CFURLRef file = lcs_url(path, len);
	if (!file) { *err = lcs_why(NULL); return NULL; }
	CFDataRef d = CFURLCreateBookmarkDataFromFile(NULL, file, &e);
	if (!d) { CFRelease(file); *err = lcs_why(e); return NULL; }
	Boolean stale = false;
	CFURLRef url = CFURLCreateByResolvingBookmarkData(NULL, d,
		kCFURLBookmarkResolutionWithoutUIMask | kCFURLBookmarkResolutionWithoutMountingMask, file, NULL, &stale, &e);
	CFRelease(d);
	CFRelease(file);
	if (!url) { *err = lcs_why(e); return NULL; }
	char *p = malloc(PATH_MAX);
	if (!CFURLGetFileSystemRepresentation(url, true, (UInt8 *)p, PATH_MAX)) {
		free(p);
		p = NULL;
		*err = lcs_why(NULL);
	}
	CFRelease(url);
	return p;
}

// Makes an alias file as the Finder does. Returns NULL, or what went wrong.
static char *lcs_write_alias(const char *target, long tlen, const char *path, long len) {
	CFErrorRef e = NULL;
	CFURLRef to = lcs_url(target, tlen), file = lcs_url(path, len);
	if (!to || !file) return lcs_why(NULL);
	CFDataRef d = CFURLCreateBookmarkData(NULL, to, kCFURLBookmarkCreationSuitableForBookmarkFile, NULL, NULL, &e);
	CFRelease(to);
	if (!d) { CFRelease(file); return lcs_why(e); }
	Boolean ok = CFURLWriteBookmarkDataToFile(d, file, kCFURLBookmarkCreationSuitableForBookmarkFile, &e);
	CFRelease(d);
	CFRelease(file);
	return ok ? NULL : lcs_why(e);
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// FollowsAliases says whether this build can tell where a Finder alias leads.
const FollowsAliases = true

// ResolveAlias is where the Finder alias at path leads. It fails when that isn't
// there, also when it is on a drive that isn't connected.
func ResolveAlias(path string) (string, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var cerr *C.char
	p := C.lcs_resolve_alias(cpath, C.long(len(path)), &cerr)
	if p == nil {
		defer C.free(unsafe.Pointer(cerr))
		return "", fmt.Errorf("macbridge: alias: %s", C.GoString(cerr))
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoString(p), nil
}

// WriteAlias makes an alias to target at path. LCS itself makes none: it is for
// tests, which can't have C of their own.
func WriteAlias(target, path string) error {
	ct, cp := C.CString(target), C.CString(path)
	defer C.free(unsafe.Pointer(ct))
	defer C.free(unsafe.Pointer(cp))
	if e := C.lcs_write_alias(ct, C.long(len(target)), cp, C.long(len(path))); e != nil {
		defer C.free(unsafe.Pointer(e))
		return fmt.Errorf("macbridge: alias: %s", C.GoString(e))
	}
	return nil
}

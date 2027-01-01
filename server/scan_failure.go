package server

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/rthaines211/gutter-server/store"
)

// rootError is a comics folder that ended a scan.
type rootError struct {
	root string
	err  error
}

func (e *rootError) Error() string {
	return fmt.Sprintf("scanner: root %s unreadable: %v", e.root, e.err)
}
func (e *rootError) Unwrap() error { return e.err }

// noRootLeft names a comics folder that went away during a scan when none that
// was there is left ("" otherwise). Folders declared offline don't count: the
// user knows about those.
func noRootLeft(comicDirs []string, there map[string]uint64) string {
	gone := ""
	for _, root := range comicDirs {
		if _, ok := there[root]; ok {
			return ""
		}
		if !store.RootOffline(root) {
			gone = root
		}
	}
	return gone
}

// scanFailure says why a scan stopped, in words for the user.
func scanFailure(err error) string {
	var root *rootError
	switch {
	case errors.As(err, &root) && errors.Is(err, fs.ErrPermission):
		return fmt.Sprintf("LCS isn't allowed to read %s. Give it permission to read that folder, then scan again. Your comics stay listed.", root.root)
	case errors.As(err, &root) && errors.Is(err, errDriveLost):
		return fmt.Sprintf("%s stopped answering. Check that its drive or share is connected, then scan again. Your comics stay listed.", root.root)
	case errors.As(err, &root):
		return fmt.Sprintf("LCS can't read %s. Check that its drive or share is connected, then scan again. Your comics stay listed.", root.root)
	case errors.Is(err, errScanFault):
		return "A fault in LCS stopped the scan. Your comics stay listed. Scan again, and if it keeps happening send the log with Report a Problem."
	case store.IsDamage(err):
		return "LCS's library file is damaged. Start LCS again and it goes back to its last good copy."
	case store.IsDiskFull(err):
		return "The disk with LCS's library file is full. Make some room, then scan again."
	}
	return fmt.Sprintf("LCS couldn't use its library file (%v). Start LCS again, then scan again.", err)
}

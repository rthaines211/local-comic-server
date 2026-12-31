package server

import (
	"errors"
	"io/fs"
	"syscall"

	"github.com/rthaines211/gutter-server/server/admin"
)

// unreadable is a folder that couldn't be read for a reason of its own.
const unreadable = "unreadable"

// folderProblem is the code for a folder that a scan had to skip, from the error
// it gave.
func folderProblem(err error) string {
	switch {
	case errors.Is(err, errRootOffline), errors.Is(err, errRootMoved), errors.Is(err, errMountGone), errors.Is(err, errDriveLost):
		return driveAway
	case errors.Is(err, fs.ErrPermission):
		return noAccess
	case errors.Is(err, fs.ErrNotExist):
		return missing
	}
	return unreadable
}

// folderText says in one or two sentences what is wrong and what to do.
func folderText(code string, err error) string {
	switch code {
	case driveAway:
		return "The drive this folder is on isn't connected. Connect it, then scan again."
	case noAccess:
		if errors.Is(err, syscall.EPERM) { // how a Mac says that its privacy settings are in the way
			return "The Mac doesn't let LCS read this folder. Allow it in System Settings, under Privacy & Security, Files & Folders, then scan again."
		}
		return "LCS isn't allowed to read this folder. In Finder, choose File, Get Info, and give yourself permission to read it. Then scan again."
	case missing:
		return "This folder was moved or deleted while LCS was looking. Scan again."
	}
	why := err
	var pe *fs.PathError
	if errors.As(err, &pe) {
		why = pe.Err
	}
	return "The drive gave an error for this folder (" + why.Error() + "). Look at it in Finder, then scan again."
}

func skippedFolder(dir string, err error) admin.SkippedFolder {
	code := folderProblem(err)
	return admin.SkippedFolder{Path: dir, Code: code, Text: folderText(code, err)}
}

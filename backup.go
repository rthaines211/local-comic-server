package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"syscall"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// runBackup does -backup and -restore: one thing, one line that says how it
// went, in words for the user, because the Mac app shows it as it is.
func runBackup(dbPath, backup, restore string, backupPlaces bool, now time.Time) (string, error) {
	if backup != "" && restore != "" {
		return "", errors.New("-backup and -restore can't go together")
	}
	if backup != "" {
		if err := store.BackUpLibrary(dbPath, backup); err != nil {
			return "", fmt.Errorf("No backup was made: %s", inWords(err))
		}
		return fmt.Sprintf("Your library is saved in %s.", filepath.Base(backup)), nil
	}
	r, err := store.RestoreLibrary(dbPath, restore, !backupPlaces, now)
	if err != nil {
		return "", fmt.Errorf("Nothing was restored: %s Your library is as it was.", inWords(err))
	}
	said := fmt.Sprintf("Restored from %s.", filepath.Base(restore))
	switch {
	case r.Places == 1:
		said += " One newer reading place was kept."
	case r.Places > 1:
		said += fmt.Sprintf(" %d newer reading places were kept.", r.Places)
	}
	if r.Kept != "" {
		said += fmt.Sprintf(" The library from before is kept as %s.", filepath.Base(r.Kept))
	}
	return said, nil
}

func inWords(err error) string {
	switch {
	case errors.Is(err, store.ErrNoLibrary):
		return "LCS has no library yet. Add a comics folder first."
	case errors.Is(err, store.ErrNotLibrary):
		return "that file isn't an LCS backup."
	case errors.Is(err, store.ErrInUse):
		return "LCS is still using the library. Stop the server and try again."
	case errors.Is(err, store.ErrSameFile):
		return "that file is the library LCS uses now."
	case store.IsDamage(err):
		return "the file is damaged."
	case store.IsDiskFull(err), errors.Is(err, syscall.ENOSPC):
		return "the disk is full."
	case errors.Is(err, fs.ErrNotExist):
		return "that file or folder isn't there."
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return "LCS may not use that folder."
	}
	return err.Error() + "."
}

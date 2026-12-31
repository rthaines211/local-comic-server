package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/store"
)

// runBackup does -backup and -restore: one thing, one line that says how it
// went, in words for the user, because the Mac app shows it as it is.
//
// A backup also opens on another computer, to move LCS there: it holds the
// settings that make sense there too. They are used only where there was no
// library yet; elsewhere restoring changes no setting.
func runBackup(cfg *config.Config, backup, restore string, backupPlaces bool, now time.Time) (string, error) {
	if backup != "" && restore != "" {
		return "", errors.New("-backup and -restore can't go together")
	}
	if backup != "" {
		settings, err := cfg.Portable()
		if err == nil {
			err = store.BackUpLibrary(cfg.DBPath, backup, map[string]string{settingsExtra: settings})
		}
		if err != nil {
			return "", fmt.Errorf("No backup was made: %s", inWords(err))
		}
		return fmt.Sprintf("Your library is saved in %s.", filepath.Base(backup)), nil
	}
	r, err := store.RestoreLibrary(cfg.DBPath, restore, !backupPlaces, now)
	if err != nil {
		return "", fmt.Errorf("Nothing was restored: %s Your library is as it was.", inWords(err))
	}
	said := fmt.Sprintf("Restored from %s.", filepath.Base(restore))
	if r.Kept == "" { // LCS is new here
		if err := cfg.TakePortable(r.Extras[settingsExtra]); err != nil {
			log.Printf("restore: the settings in the backup: %v", err)
		}
		if len(r.Folders) > 0 {
			said += fmt.Sprintf(" Now add the folders your comics are in. They were in %s.", list(r.Folders))
		}
	}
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

// settingsExtra names the settings among a backup's extras.
const settingsExtra = "settings"

func list(of []string) string {
	if n := len(of); n > 1 {
		return strings.Join(of[:n-1], ", ") + " and " + of[n-1]
	}
	return strings.Join(of, "")
}

func inWords(err error) string {
	var newer store.NewerLibrary
	if errors.As(err, &newer) {
		return "that file is from a newer LCS" + newerVersion(newer) + "."
	}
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

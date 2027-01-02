package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mattn/go-sqlite3"

	"github.com/rthaines211/gutter-server/store"
)

// stopPrefix starts the last line of a server that can't go on. The Mac app
// looks for it in the log and shows what follows, so that is a whole sentence for
// someone who has never seen a log: what is wrong, then what to do. Change it in
// the app's StopReason.swift too.
const stopPrefix = "stopped because: "

// stop logs what went wrong, then why in plain words, and ends the server. Where
// the error itself tells more than plain, that is said instead.
func stop(plain, what string, err error) {
	log.Printf("%s: %v", what, err)
	if known := knownReason(err); known != "" {
		plain = known
	}
	log.Print(stopPrefix + plain)
	os.Exit(1)
}

// knownReason is for the troubles that look the same wherever they turn up.
func knownReason(err error) string {
	var lite sqlite3.Error
	isLite := errors.As(err, &lite)
	var newer store.NewerLibrary
	if errors.As(err, &newer) {
		return "A newer LCS" + newerVersion(newer) + " used this library last. This older one changed nothing. " +
			"Install the newer LCS again, or restore the copy from before the update: gutter-before-update in the folder db-backups."
	}
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT), isLite && lite.Code == sqlite3.ErrFull,
		// Some callers pass only the words on.
		strings.Contains(err.Error(), "database or disk is full"):
		return "The disk is full. Free up some space, then start the server again."
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS),
		isLite && (lite.Code == sqlite3.ErrReadonly || lite.Code == sqlite3.ErrPerm):
		return "LCS isn't allowed to change its own files" + inFolder(err) +
			". Give your account Read & Write there, then start the server again."
	case isLite && (lite.Code == sqlite3.ErrBusy || lite.Code == sqlite3.ErrLocked):
		return "Another program is using LCS's library file. Quit it, or restart this computer."
	}
	return ""
}

// orNoRights is err, or that nothing can be written in the library's folder.
// SQLite says no more than "unable to open database file" then: a data folder of
// another user in Docker, for one.
func orNoRights(folder string, err error) error {
	if full, bad := filepath.Abs(folder); bad == nil {
		folder = full
	}
	f, no := os.CreateTemp(folder, ".lcs-may-write-*")
	if no == nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if !errors.Is(no, fs.ErrPermission) && !errors.Is(no, syscall.EROFS) {
		return err
	}
	return fmt.Errorf("%w (%v)", &fs.PathError{Op: "write in", Path: folder, Err: no}, err)
}

// newerVersion names it, when it said.
func newerVersion(n store.NewerLibrary) string {
	if n.Version == "" || n.Version == "dev" {
		return ""
	}
	return " (" + n.Version + ")"
}

// inFolder names where, when the error knows.
func inFolder(err error) string {
	var p *fs.PathError
	if errors.As(err, &p) && p.Path != "" {
		return " (" + p.Path + ")"
	}
	return ""
}

// stopPort is stop for a port that can't be used: "not allowed" is about the
// port then, not a file.
func stopPort(port int, err error) {
	log.Printf("server failed: %v", err)
	log.Print(stopPrefix + portReason(port, err))
	os.Exit(1)
}

// portReason is why the server can't listen on port.
func portReason(port int, err error) string {
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return fmt.Sprintf("Another app uses port %d. Quit that app, or choose another port in Settings.", port)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Sprintf("LCS isn't allowed to use port %d. Choose one above 1024 in Settings.", port)
	}
	return fmt.Sprintf("The server couldn't open port %d. Choose another port in Settings.", port)
}

const (
	reasonSettings = "LCS can't read its settings file, config.yaml."
	reasonFolder   = "LCS couldn't open one of your comics folders. Check that its drive is connected, or remove the folder and add it again."
	reasonLibrary  = "LCS couldn't open its library file. Restart this computer. If it happens again, report the problem."
	reasonCovers   = "LCS couldn't make the folder it keeps covers and pages in. Restart this computer. If it happens again, report the problem."
)

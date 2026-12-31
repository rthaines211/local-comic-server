package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strings"
	"syscall"

	"github.com/mattn/go-sqlite3"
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

// inFolder names where, when the error knows.
func inFolder(err error) string {
	var p *fs.PathError
	if errors.As(err, &p) && p.Path != "" {
		return " (" + p.Path + ")"
	}
	return ""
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

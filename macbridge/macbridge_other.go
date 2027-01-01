//go:build !darwin || !cgo

package macbridge

import "errors"

// Open is only available on macOS with cgo.
func Open(string) (string, error) { return "", errors.New("macbridge: macOS only") }

// FollowsAliases says whether this build can tell where a Finder alias leads.
const FollowsAliases = false

// ResolveAlias is only available on macOS with cgo.
func ResolveAlias(string) (string, error) { return "", errors.New("macbridge: macOS only") }

// WriteAlias is only available on macOS with cgo.
func WriteAlias(target, path string) error { return errors.New("macbridge: macOS only") }

// OnBattery is false: only a Mac is asked.
func OnBattery() bool { return false }

// LeaveOutOfBackups does nothing: there is no Time Machine here.
func LeaveOutOfBackups(string) error { return nil }

// OwnDisk is false: only the Mac app tells of what changes on a disk.
func OwnDisk(string) bool { return false }

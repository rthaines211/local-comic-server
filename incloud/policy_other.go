//go:build !darwin || !cgo

package incloud

// DownloadNothing does nothing here: only a Mac keeps files off the disk.
func DownloadNothing() error { return nil }

func refused(error) bool { return false }

func allowed(do func() error) error { return do() }

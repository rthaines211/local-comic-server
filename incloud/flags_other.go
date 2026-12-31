//go:build !darwin

package incloud

import "os"

const possible = false

func onlyThere(os.FileInfo) bool { return false }

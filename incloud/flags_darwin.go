package incloud

import (
	"os"
	"syscall"
)

const possible = true

const dataless = 0x40000000 // SF_DATALESS in sys/stat.h

func onlyThere(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Flags&dataless != 0
}

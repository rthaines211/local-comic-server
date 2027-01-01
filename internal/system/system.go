// Package system asks the operating system what Go's own packages don't: how full
// a disk is, which disk a folder is on, and who else has a file. It is the one
// place that knows a Mac or Linux from Windows, so that LCS can be built for all
// three.
package system

// Space is how large a disk is and what is left of it, in bytes.
type Space struct {
	Total int64
	Free  int64 // for this program, which can be less than what is empty
}

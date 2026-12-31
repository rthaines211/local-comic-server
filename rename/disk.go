package rename

import (
	"os"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Free reports whether oldPath can get the name newPath without another file or
// folder being there. A Mac's disk doesn't tell capitals apart, nor the two ways
// to write an accented letter, so asked for "Batman" it finds "batman", the very
// thing to rename.
func Free(oldPath, newPath string) bool {
	if _, err := os.Lstat(newPath); err != nil { // a link to nothing is there too
		return true
	}
	return SameEntry(oldPath, newPath)
}

// SameEntry reports whether two spellings of a path, apart in capitals or in how
// accented letters are written, are one thing on disk. The spelling alone can't
// tell: on a disk that keeps "a" and "A" apart they are two, and renaming one to
// the other would replace it.
func SameEntry(a, b string) bool {
	if !strings.EqualFold(norm.NFC.String(a), norm.NFC.String(b)) {
		return false
	}
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

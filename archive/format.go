package archive

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// format is what a comic file is inside, whatever its name says.
type format int

const (
	unknown format = iota
	isZip
	isRAR4
	isRAR5
	is7z
	isTar
	isPDF
	isEPUB
)

// formatOf says how to read the comic at path. Its first bytes decide, because
// plenty of files have the wrong ending (a RAR called .cbz); the name does when
// they say nothing.
func formatOf(path string) format {
	f := signatureOf(path)
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cbz", ".zip":
		return f.or(isZip)
	case ".cbr", ".rar":
		return f.or(isRAR4)
	case ".cb7":
		return f.or(is7z)
	case ".cbt":
		return f.or(isTar)
	case ".pdf":
		return f.or(isPDF)
	case ".epub":
		return isEPUB // a zip, too
	}
	return unknown
}

func (f format) or(other format) format {
	if f == unknown {
		return other
	}
	return f
}

// signatureOf goes by the file's contents alone. It is unknown when they say
// nothing, and also when the file can't be read: opening it gives the error.
func signatureOf(path string) format {
	f, err := os.Open(path)
	if err != nil {
		return unknown
	}
	defer f.Close()
	var b [262]byte
	n, _ := io.ReadFull(f, b[:])
	head := string(b[:n])
	for _, s := range []struct {
		magic string
		is    format
	}{
		{"PK\x03\x04", isZip},
		{"PK\x05\x06", isZip}, // an empty one
		{"Rar!\x1a\x07\x01\x00", isRAR5},
		{"Rar!\x1a\x07\x00", isRAR4},
		{"7z\xbc\xaf\x27\x1c", is7z},
		{"%PDF-", isPDF},
	} {
		if strings.HasPrefix(head, s.magic) {
			return s.is
		}
	}
	if len(head) == len(b) && head[257:] == "ustar" {
		return isTar
	}
	return unknown
}

// IsCBZ reports whether the comic at path is a zip and is called .cbz.
func IsCBZ(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".cbz") && formatOf(path) == isZip
}

// CanHoldDetails reports whether a ComicInfo.xml can be written into the comic
// at path, once it is a CBZ. A PDF has no place for one, and turning an ePUB
// into a CBZ would delete the book.
func CanHoldDetails(path string) bool {
	switch formatOf(path) {
	case unknown, isPDF, isEPUB:
		return false
	}
	return true
}

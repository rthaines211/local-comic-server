package archive

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// Reader provides access to pages in a comic archive.
type Reader interface {
	PageCount() int
	PageAt(index int) (io.ReadCloser, string, error) // reader, content-type, error
	PageNames() []string                             // sorted page entry names; index matches PageAt
	ComicInfoXML() []byte
	Close() error
}

// IsPDF reports whether a file name is a PDF's.
func IsPDF(name string) bool { return strings.EqualFold(filepath.Ext(name), ".pdf") }

// Open returns the appropriate Reader for the given comic file path.
func Open(path string) (r Reader, err error) {
	defer caught(path, &err)
	return openAs(formatOf(path), path)
}

func openAs(f format, path string) (Reader, error) {
	if f.unpacks(path) {
		return OpenCBR(path)
	}
	switch f {
	case isZip:
		r, err := OpenCBZ(path)
		if err != nil {
			return nil, err
		}
		if len(r.inner) > 0 {
			r.Close()
			return OpenCBR(path) // unpacks it, as it has to be
		}
		return r, nil
	case isPDF:
		return OpenPDF(path)
	case isEPUB:
		return OpenEPUB(path)
	}
	return nil, fmt.Errorf("unsupported format: %s", filepath.Ext(path))
}

// unpacks reports whether the comic at path, of format f, has to be unpacked to
// be read.
func (f format) unpacks(path string) bool {
	switch f {
	case isZip:
		// unarr reads zips packed in ways Go's reader doesn't know.
		return strings.EqualFold(filepath.Ext(path), ".cbr")
	case isRAR4, isRAR5, is7z, isTar:
		return true
	}
	return false
}

// OpenCBR opens a comic that has to be unpacked: a CBR, RAR, CB7 or CBT, or a
// pack of comics.
func OpenCBR(path string) (Reader, error) {
	if cbrCacheDir != "" {
		return openExtractedCBR(path)
	}
	return openCBR(path)
}

// Flaws says what is wrong with a comic that opened all the same: whether its
// file was cut off, so that pages are missing, and which pages are damaged, as
// far as opening it showed.
func Flaws(r Reader) (incomplete bool, damagedPages []int) {
	if c, ok := r.(interface{ Incomplete() bool }); ok {
		incomplete = c.Incomplete()
	}
	if c, ok := r.(interface{ DamagedPages() []int }); ok {
		damagedPages = c.DamagedPages()
	}
	return incomplete, damagedPages
}

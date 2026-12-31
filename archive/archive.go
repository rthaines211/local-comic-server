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
func Open(path string) (Reader, error) {
	switch formatOf(path) {
	case isZip:
		if strings.EqualFold(filepath.Ext(path), ".cbr") {
			break // unarr reads zips packed in ways Go's reader doesn't know
		}
		return OpenCBZ(path)
	case isPDF:
		return OpenPDF(path)
	case isEPUB:
		return OpenEPUB(path)
	case unknown:
		return nil, fmt.Errorf("unsupported format: %s", filepath.Ext(path))
	}
	return OpenCBR(path)
}

// OpenCBR opens a comic that has to be unpacked: a CBR, CB7 or CBT.
func OpenCBR(path string) (Reader, error) {
	if cbrCacheDir != "" {
		return openExtractedCBR(path)
	}
	return openCBR(path)
}

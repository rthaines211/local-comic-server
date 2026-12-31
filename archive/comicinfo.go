package archive

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// maxComicInfo is the most of a ComicInfo.xml that is read.
const maxComicInfo = 16 << 20

// ReadComicInfo returns a comic's ComicInfo.xml, nil when it has none, and
// an error when it has one that can't be read. It doesn't keep the pages, as
// Open does for a CBR, so it can be asked of every comic in a library.
func ReadComicInfo(path string) ([]byte, error) {
	f := formatOf(path)
	if f.unpacks(path) {
		return cbrComicInfo(path)
	}
	switch f {
	case isZip:
		return zipComicInfo(path)
	case isPDF:
		return nil, nil
	}
	r, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return r.ComicInfoXML(), nil
}

func isComicInfo(name string) bool {
	return !isMacJunk(name) && strings.EqualFold(filepath.Base(name), "ComicInfo.xml")
}

func zipComicInfo(path string) ([]byte, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("opening cbz: %w", err)
	}
	defer zr.Close()
	var data []byte
	for _, f := range zr.File {
		if !isComicInfo(f.Name) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", f.Name, err)
		}
		// The last one, as OpenCBZ has it.
		var b bytes.Buffer
		_, err = io.Copy(&limitedBuffer{b: &b, max: maxComicInfo}, rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", f.Name, err)
		}
		data = b.Bytes()
	}
	return data, nil
}

var errFound = errors.New("found")

func cbrComicInfo(path string) ([]byte, error) {
	var data bytes.Buffer
	err := walkCBR(path, func(name string, write func(io.Writer) error) error {
		if !isComicInfo(name) {
			return nil
		}
		if err := write(&limitedBuffer{b: &data, max: maxComicInfo}); err != nil {
			return fmt.Errorf("reading %s: %w", name, err)
		}
		return errFound
	})
	if err != nil && !errors.Is(err, errFound) {
		return nil, err
	}
	return data.Bytes(), nil
}

// limitedBuffer fails once it would hold more than max.
type limitedBuffer struct {
	b    *bytes.Buffer
	max  int
	full bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > l.max {
		l.full = true
		return 0, errors.New("too large")
	}
	return l.b.Write(p)
}

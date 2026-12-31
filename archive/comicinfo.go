package archive

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// maxComicInfo is the most of a ComicInfo.xml that is read.
const maxComicInfo = 16 << 20

// details are the files with details that a comic can have. ComicInfo.xml comes
// first: the other is only used without it.
type details struct{ comic, metron []byte }

func (d *details) set(name string, data []byte) {
	if isComicInfo(name) {
		d.comic = data
	} else {
		d.metron = data
	}
}

func (d *details) xml() []byte {
	if d.comic != nil {
		return d.comic
	}
	return d.metron
}

// ReadDetails returns what metadata.ParseComicInfo reads of a comic: its
// ComicInfo.xml, else its MetronInfo.xml, nil when it has none, and an error when
// they can't be read. It doesn't keep the pages, as
// Open does for a CBR, so it can be asked of every comic in a library.
func ReadDetails(path string) ([]byte, error) {
	comic, metron, err := ReadBothDetails(path)
	return (&details{comic, metron}).xml(), err
}

// ReadBothDetails is ReadDetails for who writes a ComicInfo.xml, and must know
// which of the two it is.
func ReadBothDetails(path string) (comicInfo, metronInfo []byte, err error) {
	defer caught(path, &err)
	var d details
	f := formatOf(path)
	switch {
	case f.unpacks(path):
		d, err = cbrDetails(path)
	case f == isZip:
		d, err = zipDetails(path)
	case f == isPDF:
	default:
		r, err := Open(path)
		if err != nil {
			return nil, nil, err
		}
		defer r.Close()
		return r.ComicInfoXML(), nil, nil // an ePUB has one made for it
	}
	return d.comic, d.metron, err
}

func isComicInfo(name string) bool {
	return !isMacJunk(name) && strings.EqualFold(filepath.Base(name), "ComicInfo.xml")
}

func isMetronInfo(name string) bool {
	return !isMacJunk(name) && strings.EqualFold(filepath.Base(name), "MetronInfo.xml")
}

func isDetails(name string) bool { return isComicInfo(name) || isMetronInfo(name) }

func zipDetails(path string) (d details, err error) {
	zr, err := openZip(path)
	if err != nil {
		return d, fmt.Errorf("opening cbz: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !isDetails(f.Name) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return details{}, fmt.Errorf("reading %s: %w", f.Name, err)
		}
		// The last one, as OpenCBZ has it.
		var b bytes.Buffer
		_, err = io.Copy(&limitedBuffer{&b}, rc)
		rc.Close()
		if err != nil {
			return details{}, fmt.Errorf("reading %s: %w", f.Name, err)
		}
		d.set(f.Name, b.Bytes())
	}
	return d, nil
}

var errFound = errors.New("found")

func cbrDetails(path string) (d details, err error) {
	err = walkCBR(path, func(name string, write func(io.Writer) error) error {
		if !isDetails(name) {
			return nil
		}
		var b bytes.Buffer
		if err := write(&limitedBuffer{&b}); err != nil {
			return fmt.Errorf("reading %s: %w", name, err)
		}
		d.set(name, b.Bytes())
		if d.comic != nil {
			return errFound
		}
		return nil
	})
	if err := orIncomplete(err); err != nil && !errors.Is(err, errFound) {
		return details{}, err
	}
	return d, nil
}

type limitedBuffer struct{ b *bytes.Buffer }

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > maxComicInfo {
		return 0, errors.New("ComicInfo.xml is too large")
	}
	return l.b.Write(p)
}

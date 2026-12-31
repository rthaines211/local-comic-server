package archive

import (
	"bytes"
	"fmt"
	"io"
)

// Front is what a scan wants of a comic: its details and its first page.
type Front struct {
	ComicInfo []byte // nil when it has none
	Page      []byte
	PageErr   error // why there is no Page, for a comic that did open
}

// maxFrontPage is the largest first page read; a var for tests.
var maxFrontPage = 128 << 20

// ReadFront reads a comic's Front. Unlike Open it never unpacks a CBR, CB7 or
// CBT to disk, so it can be asked of a whole library. It fails when the comic
// can't be opened.
func ReadFront(path string) (Front, error) {
	f := formatOf(path)
	if f.unpacks(path) {
		return unpackedFront(path)
	}
	r, err := openAs(f, path)
	if err != nil {
		return Front{}, err
	}
	defer r.Close()
	front := Front{ComicInfo: r.ComicInfoXML()}
	rc, _, err := r.PageAt(0)
	if err != nil {
		front.PageErr = err
		return front, nil
	}
	defer rc.Close()
	front.Page, front.PageErr = io.ReadAll(rc)
	return front, nil
}

// unpackedFront goes through the archive once. Its files can be in any order,
// so it reads each page that comes before the ones it saw, and keeps one.
func unpackedFront(path string) (Front, error) {
	var front Front
	first := "" // the name of the page that is kept
	hasInfo := false
	err := walkCBR(path, func(name string, write func(io.Writer) error) error {
		switch {
		case isComicInfo(name):
			if hasInfo {
				return nil
			}
			hasInfo = true
			b := limitedBuffer{b: new(bytes.Buffer), max: maxComicInfo}
			if write(&b) == nil { // else the pages can still be read
				front.ComicInfo = b.b.Bytes()
			}
		case isImageName(name) && !isMacJunk(name) && (first == "" || PageLess(name, first)):
			first = name
			b := limitedBuffer{b: new(bytes.Buffer), max: maxFrontPage}
			err := write(&b)
			if err != nil && !b.full {
				return fmt.Errorf("reading %s: %w", name, err)
			}
			front.Page, front.PageErr = b.b.Bytes(), nil
			if b.full {
				front.Page, front.PageErr = nil, fmt.Errorf("reading %s: %w", name, ErrTooLarge)
			}
		}
		return nil
	})
	if err != nil {
		return Front{}, err
	}
	if first == "" {
		front.PageErr = ErrEmpty
	}
	return front, nil
}

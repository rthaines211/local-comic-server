package archive

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// OpenFront opens a comic for its first n pages: PageCount is n at most. An
// archive that has to be unpacked is unpacked only that far, and into memory.
func OpenFront(path string, n int) (Reader, error) {
	if f := formatOf(path); f == isZip && !f.unpacks(path) {
		r, err := OpenCBZ(path)
		if err != nil {
			return nil, err
		}
		if len(r.inner) > 0 {
			return packFront(r, n)
		}
		return r, nil
	}
	return openFront(path, n)
}

func openFront(path string, n int) (Reader, error) {
	f := formatOf(path)
	if f == isZip && !f.unpacks(path) {
		return OpenCBZ(path)
	}
	if !f.unpacks(path) {
		return openAs(f, path)
	}
	if cbrCacheDir != "" {
		if _, err := os.Stat(filepath.Join(cbrCacheDir, cbrCacheKey(path), ".extracted")); err == nil {
			return Open(path) // unpacked already
		}
	}
	var names []string
	info := true // got it, or there is none
	last := ""   // the page at the end of the file
	err := walkCBR(path, func(name string, _ func(io.Writer) error) error {
		if isComicInfo(name) {
			info = false
		}
		if isImageName(name) && !isMacJunk(name) {
			names = append(names, name)
			last = name
		}
		return nil
	})
	cut := errors.Is(err, ErrIncomplete)
	if err != nil && (!cut || len(names) == 0) {
		return nil, err
	}
	if len(names) == 0 {
		if found, err := pagesByContent(path); err == nil {
			names = slices.Collect(maps.Keys(found))
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return PageLess(names[i], names[j]) })
	names = names[:min(n, len(names))]

	r := &frontReader{names: names, pages: map[string][]byte{}}
	got := map[string]bool{}
	enough := errors.New("enough")
	err = walkCBR(path, func(name string, write func(io.Writer) error) error {
		if !isComicInfo(name) && !slices.Contains(names, name) {
			return nil
		}
		var b bytes.Buffer
		err := write(&pageLimit{w: &b})
		switch {
		case isComicInfo(name):
			if info = true; err == nil {
				r.info = b.Bytes()
			}
		case err != nil && cut && name == last: // cut off itself, so it isn't shown
			r.names = slices.DeleteFunc(slices.Clone(r.names), func(n string) bool { return n == name })
		case err == nil || showsStill(b.Bytes(), err):
			r.pages[name] = b.Bytes()
		}
		if !isComicInfo(name) {
			got[name] = true
		}
		if info && len(got) == len(names) {
			return enough
		}
		return nil // another page may be fine
	})
	if err != nil && !errors.Is(err, enough) && len(r.pages) == 0 {
		return nil, err
	}
	if cut && len(r.names) == 0 {
		return nil, errors.New("cut off in its first page")
	}
	return r, nil
}

type frontReader struct {
	names []string
	pages map[string][]byte // without the damaged ones
	info  []byte
}

func (r *frontReader) PageCount() int       { return len(r.names) }
func (r *frontReader) PageNames() []string  { return r.names }
func (r *frontReader) ComicInfoXML() []byte { return r.info }
func (r *frontReader) Close() error         { return nil }

func (r *frontReader) PageAt(i int) (io.ReadCloser, string, error) {
	if i < 0 || i >= len(r.names) {
		return nil, "", fmt.Errorf("page index %d out of range (0-%d)", i, len(r.names)-1)
	}
	data, ok := r.pages[r.names[i]]
	if !ok {
		return nil, "", fmt.Errorf("reading page %d: damaged", i)
	}
	rc, contentType := servePage(data, imageExts[strings.ToLower(filepath.Ext(r.names[i]))])
	return rc, contentType, nil
}

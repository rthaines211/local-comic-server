package archive

import (
	"bytes"
	"cmp"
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
func OpenFront(path string, n int) (_ Reader, err error) {
	defer caught(path, &err)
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
	infos := 0 // files with details
	last := "" // the page at the end of the file
	err := walkCBR(path, func(name string, _ func(io.Writer) error) error {
		if isDetails(name) {
			infos++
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
	all := names
	names = names[:min(n, len(names))]

	r := &frontReader{path: path, all: all, names: names, pages: map[string][]byte{}}
	got := map[string]bool{}
	var info details
	enough := errors.New("enough")
	err = walkCBR(path, func(name string, write func(io.Writer) error) error {
		if !isDetails(name) && !slices.Contains(names, name) {
			return nil
		}
		var b bytes.Buffer
		err := write(&pageLimit{w: &b})
		switch {
		case isDetails(name):
			if infos--; err == nil {
				info.set(name, b.Bytes())
			}
		case err != nil && cut && name == last: // cut off itself, so it isn't shown
			r.names = slices.DeleteFunc(slices.Clone(r.names), func(n string) bool { return n == name })
		case err == nil || showsStill(b.Bytes(), err):
			r.pages[name] = b.Bytes()
		}
		if !isDetails(name) {
			got[name] = true
		}
		if infos <= 0 && len(got) == len(names) {
			return enough
		}
		return nil // another page may be fine
	})
	r.info = info.xml()
	if err != nil && !errors.Is(err, enough) && len(r.pages) == 0 {
		return nil, err
	}
	if cut && len(r.names) == 0 {
		return nil, errors.New("cut off in its first page")
	}
	return r, nil
}

type frontReader struct {
	path  string
	all   []string // every page of the comic
	names []string
	pages map[string][]byte // without the damaged ones
	info  []byte
}

func (r *frontReader) PageCount() int       { return len(r.names) }
func (r *frontReader) PageNames() []string  { return r.names }
func (r *frontReader) ComicInfoXML() []byte { return r.info }
func (r *frontReader) Close() error         { return nil }

// AnyPage is r.PageAt, and for a comic from OpenFront it also gives a page after
// the first ones, which takes going through the comic once more.
func AnyPage(r Reader, i int) (io.ReadCloser, string, error) {
	if f, ok := r.(*frontReader); ok && i >= len(f.names) && i < len(f.all) {
		name := f.all[i]
		var b bytes.Buffer
		err := walkCBR(f.path, func(n string, write func(io.Writer) error) error {
			if n != name {
				return nil
			}
			if err := write(&pageLimit{w: &b}); err != nil && !showsStill(b.Bytes(), err) {
				return err
			}
			return errFound
		})
		if !errors.Is(err, errFound) {
			return nil, "", fmt.Errorf("reading page %d: %w", i, cmp.Or(err, errDamagedPage))
		}
		rc, contentType := servePage(b.Bytes(), imageExts[strings.ToLower(filepath.Ext(name))])
		return rc, contentType, nil
	}
	return r.PageAt(i)
}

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

// OpenPage is PageAt for the page's file as it is.
func (r *frontReader) OpenPage(i int) (io.ReadCloser, error) {
	if i < 0 || i >= len(r.names) || r.pages[r.names[i]] == nil {
		return nil, fmt.Errorf("reading page %d: damaged", i)
	}
	return io.NopCloser(bytes.NewReader(r.pages[r.names[i]])), nil
}

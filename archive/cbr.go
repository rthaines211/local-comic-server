package archive

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

type CBRReader struct {
	pages    []cbrPage
	comicXML []byte
	cut      bool
}

type cbrPage struct {
	name    string
	data    []byte
	damaged bool // data is empty, or has a flaw

	tooLarge bool
}

func openCBR(path string) (*CBRReader, error) {
	r := &CBRReader{}
	var found details
	n, damaged, cut, err := walkPages(path, func(name string, info bool, write func(io.Writer) error) error {
		var data bytes.Buffer
		err := write(&pageLimit{w: &data})
		if err != nil && !showsStill(data.Bytes(), err) {
			data = bytes.Buffer{}
		}
		if !info {
			r.pages = append(r.pages, cbrPage{name: name, data: data.Bytes(), tooLarge: errors.Is(err, ErrTooLarge)})
		} else if err == nil {
			found.set(name, data.Bytes())
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	r.pages, r.cut, r.comicXML = r.pages[:n], cut, found.xml()
	for i := range damaged {
		r.pages[i].damaged = true
	}

	sort.SliceStable(r.pages, func(i, j int) bool {
		return PageLess(r.pages[i].name, r.pages[j].name)
	})

	return r, nil
}

// Incomplete reports whether the file was cut off, so that pages are missing.
func (r *CBRReader) Incomplete() bool { return r.cut }

// DamagedPages lists the pages that can't be shown, or not without a flaw.
func (r *CBRReader) DamagedPages() (out []int) {
	for i, p := range r.pages {
		if p.damaged {
			out = append(out, i)
		}
	}
	return out
}

func (r *CBRReader) PageCount() int { return len(r.pages) }

func (r *CBRReader) PageNames() []string {
	out := make([]string, len(r.pages))
	for i, p := range r.pages {
		out[i] = p.name
	}
	return out
}

func (r *CBRReader) PageAt(index int) (io.ReadCloser, string, error) {
	if index < 0 || index >= len(r.pages) {
		return nil, "", fmt.Errorf("page index %d out of range (0-%d)", index, len(r.pages)-1)
	}
	page := r.pages[index]
	if page.tooLarge {
		return nil, "", fmt.Errorf("reading page %d: %w", index, ErrTooLarge)
	}
	if len(page.data) == 0 {
		return nil, "", fmt.Errorf("page %d: %w", index, errDamagedPage)
	}
	rc, contentType := servePage(page.data, imageExts[strings.ToLower(filepath.Ext(page.name))])
	return rc, contentType, nil
}

// OpenPage is PageAt for the page's file as it is.
func (r *CBRReader) OpenPage(index int) (io.ReadCloser, error) {
	if index < 0 || index >= len(r.pages) || len(r.pages[index].data) == 0 {
		return nil, fmt.Errorf("page %d: %w", index, errDamagedPage)
	}
	return io.NopCloser(bytes.NewReader(r.pages[index].data)), nil
}

func (r *CBRReader) ComicInfoXML() []byte { return r.comicXML }
func (r *CBRReader) Close() error         { return nil }

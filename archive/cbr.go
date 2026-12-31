package archive

import (
	"bytes"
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
}

func openCBR(path string) (*CBRReader, error) {
	r := &CBRReader{}
	var found details
	n, damaged, cut, err := walkPages(path, func(name string, info bool, write func(io.Writer) error) error {
		var data bytes.Buffer
		err := write(&data)
		if err != nil && !showsStill(data.Bytes(), err) {
			data.Reset()
		}
		if !info {
			r.pages = append(r.pages, cbrPage{name: name, data: data.Bytes()})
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
	if len(page.data) == 0 {
		return nil, "", fmt.Errorf("page %d: %w", index, errDamagedPage)
	}
	ext := strings.ToLower(filepath.Ext(page.name))
	contentType := imageExts[ext]
	return io.NopCloser(bytes.NewReader(page.data)), contentType, nil
}

func (r *CBRReader) ComicInfoXML() []byte { return r.comicXML }
func (r *CBRReader) Close() error         { return nil }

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
}

type cbrPage struct {
	name string
	data []byte

	tooLarge bool
}

func openCBR(path string) (*CBRReader, error) {
	r, err := readCBR(path, isImageName)
	if err != nil || len(r.pages) > 0 {
		return r, err
	}
	names, err := pagesByContent(path)
	if err != nil || len(names) == 0 {
		return r, nil
	}
	return readCBR(path, func(name string) bool { return names[name] })
}

func readCBR(path string, isPage func(name string) bool) (*CBRReader, error) {
	r := &CBRReader{}
	err := walkCBR(path, func(name string, write func(io.Writer) error) error {
		info := strings.EqualFold(filepath.Base(name), "ComicInfo.xml")
		if isMacJunk(name) || !info && !isPage(name) {
			return nil
		}
		var data bytes.Buffer
		if err := write(&pageLimit{w: &data}); errors.Is(err, ErrTooLarge) && !info {
			r.pages = append(r.pages, cbrPage{name: name, tooLarge: true}) // the others are fine
			return nil
		} else if err != nil {
			return fmt.Errorf("reading %s: %w", name, err)
		}
		if info {
			r.comicXML = data.Bytes()
		} else {
			r.pages = append(r.pages, cbrPage{name: name, data: data.Bytes()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(r.pages, func(i, j int) bool {
		return PageLess(r.pages[i].name, r.pages[j].name)
	})

	return r, nil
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
	rc, contentType := servePage(page.data, imageExts[strings.ToLower(filepath.Ext(page.name))])
	return rc, contentType, nil
}

func (r *CBRReader) ComicInfoXML() []byte { return r.comicXML }
func (r *CBRReader) Close() error         { return nil }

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
}

type cbrPage struct {
	name string
	data []byte
}

func openCBR(path string) (*CBRReader, error) {
	r := &CBRReader{}
	err := walkCBR(path, func(name string, write func(io.Writer) error) error {
		info := strings.EqualFold(filepath.Base(name), "ComicInfo.xml")
		if isMacJunk(name) || !info && !isImageName(name) {
			return nil
		}
		var data bytes.Buffer
		if err := write(&data); err != nil {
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
	ext := strings.ToLower(filepath.Ext(page.name))
	contentType := imageExts[ext]
	return io.NopCloser(bytes.NewReader(page.data)), contentType, nil
}

func (r *CBRReader) ComicInfoXML() []byte { return r.comicXML }
func (r *CBRReader) Close() error         { return nil }

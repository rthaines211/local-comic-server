package archive

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

// CBZReader reads pages from a CBZ (ZIP) comic archive.
type CBZReader struct {
	zr       *zipFile
	pages    []*zip.File
	comicXML []byte
	types    map[*zip.File]string // for pages whose name doesn't say; see OpenEPUB
	inner    []*zip.File          // the comics in it, when it is a pack of them; see pack.go
}

// isMacJunk reports whether an archive entry is one of the hidden files a Mac
// adds beside the real ones: "__MACOSX/Saga 001/._01.jpg" for each page when
// Finder zips a folder, or "._01.jpg" next to 01.jpg. They have a picture's
// name but hold no picture.
func isMacJunk(name string) bool {
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' })
	for _, p := range parts {
		if strings.EqualFold(p, "__MACOSX") {
			return true
		}
	}
	return len(parts) > 0 && strings.HasPrefix(parts[len(parts)-1], "._")
}

// zipPagesByContent finds the pages of a comic in which nothing is named like a
// picture. Only then: beside named pages, such a file is something else.
func zipPagesByContent(files []*zip.File) (pages []*zip.File) {
	for _, f := range files {
		if isMacJunk(f.Name) || isDetails(f.Name) || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		head := make([]byte, pictureHead)
		n, _ := io.ReadFull(rc, head)
		rc.Close()
		if pictureType(head[:n]) != "" {
			pages = append(pages, f)
		}
	}
	return pages
}

// OpenCBZ opens a CBZ file and returns a CBZReader. Of one that was cut off it
// has the pages that are there in full.
func OpenCBZ(path string) (*CBZReader, error) {
	zr, err := openZip(path)
	if err != nil {
		return nil, fmt.Errorf("opening cbz: %w", err)
	}
	r := &CBZReader{zr: zr}
	var info details
	for _, f := range zr.File {
		if isMacJunk(f.Name) {
			continue
		}
		name := strings.ToLower(filepath.Base(f.Name))
		if isDetails(f.Name) {
			rc, err := f.Open()
			if err == nil {
				var b bytes.Buffer
				io.Copy(&limitedBuffer{&b}, rc)
				info.set(name, b.Bytes())
				rc.Close()
			}
			continue
		}
		if isImageName(name) {
			r.pages = append(r.pages, f)
		} else if isInnerComic(name) {
			r.inner = append(r.inner, f)
		}
	}
	r.comicXML = info.xml()
	if len(r.pages) > len(r.inner) {
		r.inner = nil // a comic with something extra
	}
	if len(r.pages) == 0 && len(r.inner) == 0 {
		r.pages = zipPagesByContent(zr.File)
	}
	sort.Slice(r.pages, func(i, j int) bool {
		return PageLess(r.pages[i].Name, r.pages[j].Name)
	})
	sort.SliceStable(r.inner, func(i, j int) bool { return PageLess(r.inner[i].Name, r.inner[j].Name) })
	if len(r.pages) > 0 && r.pages[0].Flags&1 != 0 {
		zr.Close()
		return nil, fmt.Errorf("opening cbz: %w", ErrLocked)
	}
	if len(r.pages) == 0 && len(r.inner) == 0 && zr.lost != nil {
		zr.Close()
		return nil, fmt.Errorf("opening cbz: %w", zr.lost)
	}
	return r, nil
}

// Incomplete reports whether the file was cut off, so that pages are missing.
func (r *CBZReader) Incomplete() bool { return r.zr.cut }

// PageCount returns the number of image pages in the archive.
func (r *CBZReader) PageCount() int { return len(r.pages) }

// PageNames returns the page entry names in served order.
func (r *CBZReader) PageNames() []string {
	out := make([]string, len(r.pages))
	for i, f := range r.pages {
		out[i] = f.Name
	}
	return out
}

// PageAt returns a reader for the page at the given index, along with its content type.
func (r *CBZReader) PageAt(index int) (io.ReadCloser, string, error) {
	if index < 0 || index >= len(r.pages) {
		return nil, "", fmt.Errorf("page index %d out of range (0-%d)", index, len(r.pages)-1)
	}
	f := r.pages[index]
	ext := strings.ToLower(filepath.Ext(f.Name))
	contentType := imageExts[ext]
	if contentType == "" {
		contentType = r.types[f]
	}
	rc, err := f.Open()
	if err != nil {
		return nil, "", fmt.Errorf("opening page %d: %w", index, err)
	}
	data, err := readPage(rc, f.UncompressedSize64)
	rc.Close()
	if err != nil {
		return nil, "", fmt.Errorf("reading page %d: %w", index, err)
	}
	page, contentType := servePage(data, contentType)
	return page, contentType, nil
}

// OpenPage is PageAt for who needs only the start of a page: the rest isn't read
// from the drive, and a page that is damaged further on isn't noticed. Close it
// before the comic.
func (r *CBZReader) OpenPage(index int) (io.ReadCloser, error) {
	if index < 0 || index >= len(r.pages) {
		return nil, fmt.Errorf("page index %d out of range (0-%d)", index, len(r.pages)-1)
	}
	f := r.pages[index]
	if f.UncompressedSize64 > uint64(maxPageBytes) {
		return nil, fmt.Errorf("opening page %d: %w", index, ErrTooLarge)
	}
	return f.Open()
}

// ComicInfoXML returns the raw bytes of ComicInfo.xml if present, else of
// MetronInfo.xml, or nil.
func (r *CBZReader) ComicInfoXML() []byte { return r.comicXML }

// Close releases resources held by the CBZReader.
func (r *CBZReader) Close() error { return r.zr.Close() }

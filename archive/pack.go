package archive

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/nwaples/rardecode/v2"
)

// A pack is a CBZ with whole comics in it instead of pages. It is read as one
// comic, with a folder of pages for each, and folders are chapters
// (metadata.FolderChapters). Pictures beside the comics are pages too, as long as
// there are no more of them than comics.

// innerComics are the endings of a comic in a pack, and what to call a copy of it
// so that formatOf knows it.
var innerComics = map[string]string{
	".cbz": ".cbz", ".zip": ".cbz",
	".cbr": ".cbr", ".rar": ".cbr",
	".cb7": ".cb7", ".7z": ".cb7",
	".cbt": ".cbt",
}

func isInnerComic(name string) bool { return innerComics[strings.ToLower(path.Ext(name))] != "" }

func isPack(path string) bool {
	if formatOf(path) != isZip {
		return false
	}
	r, err := OpenCBZ(path)
	if err != nil {
		return false
	}
	defer r.Close()
	return len(r.inner) > 0
}

// walkPack is walkCBR for a pack. A comic in it that can't be read is left out,
// unless none can. Their own details are left out too: each is about one comic.
func walkPack(path string, visit func(name string, write func(io.Writer) error) error) error {
	r, err := OpenCBZ(path)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.zr.File {
		if isComicInfo(f.Name) || isImageName(f.Name) && !isMacJunk(f.Name) {
			if err := visit(f.Name, copyZipFile(f)); err != nil {
				return err
			}
		}
	}
	read := 0
	var bad error
	for _, f := range r.inner {
		err, ours := walkInner(f, visit)
		switch {
		case err == nil:
			read++
		case errors.Is(err, ErrIncomplete):
			read++ // what there is of it was
			log.Printf("a comic in %s: %s: %v", filepath.Base(path), f.Name, err)
		case ours:
			return err
		default:
			bad = fmt.Errorf("%s: %w", f.Name, err)
			log.Printf("a comic in %s: %v", filepath.Base(path), bad)
		}
	}
	if read == 0 {
		return bad
	}
	if r.Incomplete() {
		return ErrIncomplete
	}
	return nil
}

func copyZipFile(f *zip.File) func(io.Writer) error {
	return func(w io.Writer) error {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		_, err = io.Copy(w, rc)
		return err
	}
}

// walkInner walks one comic of a pack. ours says that the error isn't the
// comic's: visit wants to stop.
func walkInner(f *zip.File, visit func(name string, write func(io.Writer) error) error) (err error, ours bool) {
	tmp, err := unpackInner(f)
	if err != nil {
		return err, isDiskFull(err)
	}
	defer os.Remove(tmp)
	folder := strings.TrimSuffix(f.Name, path.Ext(f.Name))
	each := func(name string, write func(io.Writer) error) error {
		if isMacJunk(name) || isComicInfo(name) {
			return nil
		}
		err := visit(folder+"/"+name, write)
		ours = err != nil
		return err
	}
	if err := listLock(tmp); err != nil {
		return err, false
	}
	// Not walkCBR: a pack in a pack can go on for ever.
	if formatOf(tmp) == isZip {
		err = walkZip(tmp, each)
	} else {
		err = walkArchive(tmp, false, each)
	}
	return err, ours
}

// listLock returns ErrLocked for a RAR with a locked page.
func listLock(path string) error {
	if f := formatOf(path); f != isRAR4 && f != isRAR5 {
		return nil
	}
	err := listRAR(path, func(h *rardecode.FileHeader) bool { return isImageName(h.Name) && !isMacJunk(h.Name) })
	if err != nil && problemOf(err) == Locked {
		return err
	}
	return nil
}

func walkZip(path string, visit func(name string, write func(io.Writer) error) error) error {
	r, err := OpenCBZ(path)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.pages {
		if err := visit(f.Name, copyZipFile(f)); err != nil {
			return err
		}
	}
	if r.Incomplete() {
		return ErrIncomplete
	}
	return nil
}

// unpackInner copies a comic out of a pack. Remove the file when done.
func unpackInner(f *zip.File) (string, error) {
	if f.Flags&1 != 0 {
		return "", ErrLocked
	}
	tmp, err := os.CreateTemp("", "lcs-pack-*"+innerComics[strings.ToLower(path.Ext(f.Name))])
	if err != nil {
		return "", err
	}
	err = copyZipFile(f)(tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// packFront is OpenFront for a pack: the first pages of its first good comic,
// or the pictures beside the comics. It takes over pack.
func packFront(pack *CBZReader, n int) (Reader, error) {
	if len(pack.pages) > 0 {
		return pack, nil
	}
	defer pack.Close()
	err := ErrEmpty
	for _, f := range pack.inner[:min(len(pack.inner), 5)] {
		var tmp string
		if tmp, err = unpackInner(f); err != nil {
			if isDiskFull(err) {
				break
			}
			continue
		}
		var r Reader
		if r, err = openFront(tmp, n); err == nil {
			return &innerFront{r, pack.comicXML, tmp}, nil
		}
		os.Remove(tmp)
	}
	return nil, fmt.Errorf("opening a pack: %w", err)
}

type innerFront struct {
	Reader
	info []byte
	tmp  string
}

func (r *innerFront) ComicInfoXML() []byte { return r.info }

func (r *innerFront) Close() error {
	defer os.Remove(r.tmp)
	return r.Reader.Close()
}

// pagesByContent finds the pages of a comic that has to be unpacked and in which
// nothing is named like a picture.
func pagesByContent(path string) (map[string]bool, error) {
	pages := map[string]bool{}
	err := walkCBR(path, func(name string, write func(io.Writer) error) error {
		if isMacJunk(name) || isComicInfo(name) {
			return nil
		}
		var h headTaste
		write(&h) // it stops this; a real error comes back with the next file
		if pictureType(h.b) != "" {
			pages[name] = true
		}
		return nil
	})
	return pages, orIncomplete(err)
}

// headTaste takes the first pictureHead bytes and ends the reading.
type headTaste struct{ b []byte }

func (h *headTaste) Write(b []byte) (int, error) {
	h.b = append(h.b, b[:min(len(b), pictureHead-len(h.b))]...)
	if len(h.b) == pictureHead {
		return 0, errFound
	}
	return len(b), nil
}

func isDiskFull(err error) bool { return errors.Is(err, errDiskFull) }

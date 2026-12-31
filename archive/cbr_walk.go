package archive

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/gen2brain/go-unarr"
	"github.com/nwaples/rardecode/v2"
)

// maxRARDictionary is the most memory one RAR 5 file may ask for to be
// unpacked. SpinRack has the same limit for files opened on the iPad.
const maxRARDictionary = 256 << 20

// walkCBR calls visit for each file in the archive, in archive order. write
// copies the file's contents, and is only good until visit returns.
//
// unarr reads RAR up to 4, zip and 7z. It can't read RAR 5, which is what
// WinRAR makes now, and Go's own tar reader is the better one.
//
// A reader makes do with what it can get of a damaged archive: an end that
// can't be read is taken for the end, and a last page with a wrong checksum is
// shown. walkWholeCBR doesn't.
//
// A pack of comics is walked as one with a folder for each; see walkPack.
func walkCBR(path string, visit func(name string, write func(io.Writer) error) error) error {
	if isPack(path) {
		return walkPack(path, visit)
	}
	return walkArchive(path, false, visit)
}

// walkWholeCBR is walkCBR for when the archive is going to be deleted: it fails
// unless every file in it was handed over, and handed over right.
func walkWholeCBR(path string, visit func(name string, write func(io.Writer) error) error) error {
	return walkArchive(path, true, visit)
}

func walkArchive(path string, whole bool, visit func(name string, write func(io.Writer) error) error) error {
	switch formatOf(path) {
	case isRAR5:
		return walkRAR5(path, whole, visit)
	case isTar:
		return walkTar(path, whole, visit)
	case is7z:
		sevenZipSlot <- struct{}{}
		defer func() { <-sevenZipSlot }()
		if err := check7zSize(path); err != nil {
			return err
		}
	}
	// unarr hands over what is locked as if it were the pages.
	if err := findLock(path); err != nil {
		return fmt.Errorf("opening cbr: %w", err)
	}
	a, err := unarr.NewArchive(path)
	if err != nil {
		return fmt.Errorf("opening cbr: %w", err)
	}
	defer a.Close()
	for {
		if err := a.Entry(); err == io.EOF || err != nil && !whole {
			return nil
		} else if err != nil {
			return fmt.Errorf("reading cbr: %w", err)
		}
		err := visit(a.Name(), func(w io.Writer) error {
			if whole {
				return copyWhole(w, a)
			}
			// go-unarr's Read always reports len(b) bytes and only signals EOF on a
			// decoder failure, so an unbounded io.Copy over-reads past the entry.
			// Copy exactly the declared size, like unarr's own ReadAll does.
			_, err := io.CopyN(w, a, int64(a.Size()))
			return err
		})
		if err != nil {
			return err
		}
	}
}

// copyWhole copies the current entry of a and fails if any of it is wrong.
// io.CopyN can't: a.Read says the buffer is full whatever happened, and an error
// in the last piece, where unarr finds the wrong checksum, is dropped.
func copyWhole(w io.Writer, a *unarr.Archive) error {
	buf := make([]byte, 64<<10)
	for left := a.Size(); left > 0; {
		b := buf[:min(left, len(buf))]
		if _, err := a.Read(b); err != nil {
			return errors.New("damaged")
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
		left -= len(b)
	}
	return nil
}

// A 7z packs its files together, usually all of them, and unarr unpacks such a
// block whole, in memory. So one at a time, and none over max7zBytes.
var sevenZipSlot = make(chan struct{}, 1)

var max7zBytes int64 = 2 << 30 // a var for tests

func check7zSize(path string) error {
	a, err := unarr.NewArchive(path)
	if err != nil {
		return fmt.Errorf("opening cb7: %w", err)
	}
	defer a.Close()
	var total int64
	for a.Entry() == nil {
		if total += int64(a.Size()); total > max7zBytes {
			return fmt.Errorf("opening cb7: %w: over %d MB unpacked", ErrTooLarge, max7zBytes>>20)
		}
		if isImageName(a.Name()) && int64(a.Size()) > maxPageBytes { // with the pages beside it
			return fmt.Errorf("opening cb7: %w: a page over %d MB", ErrTooLarge, maxPageBytes>>20)
		}
	}
	return nil
}

func walkTar(path string, whole bool, visit func(name string, write func(io.Writer) error) error) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening cbt: %w", err)
	}
	defer f.Close()
	r := tar.NewReader(f)
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading cbt: %w", err)
		}
		switch h.Typeflag {
		case tar.TypeDir, tar.TypeXGlobalHeader:
			continue
		case tar.TypeReg:
		default: // a link, which has no contents of its own
			if whole {
				return fmt.Errorf("reading cbt: %s isn't a plain file", h.Name)
			}
			continue
		}
		if err := visit(h.Name, func(w io.Writer) error {
			_, err := io.Copy(w, r)
			return err
		}); err != nil {
			return err
		}
	}
}

func walkRAR5(path string, whole bool, visit func(name string, write func(io.Writer) error) error) (err error) {
	// A damaged file must not take the whole server down with it.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("reading cbr: damaged RAR: %v", p)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening cbr: %w", err)
	}
	defer f.Close()
	// Not rardecode.OpenReader: that looks for further parts by name, and the
	// file after "Saga 001.cbr" is the next comic.
	r, err := rardecode.NewReader(f, rardecode.MaxDictionarySize(maxRARDictionary))
	if err != nil {
		return fmt.Errorf("opening cbr: %w", err)
	}
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading cbr: %w", err)
		}
		if h.IsDir {
			continue
		}
		if h.LinkType != rardecode.LinkTypeNone { // it has no contents of its own
			if whole {
				return fmt.Errorf("reading cbr: %s is only a link to another file", h.Name)
			}
			continue
		}
		if err := visit(h.Name, func(w io.Writer) error {
			_, err := io.Copy(w, r)
			return err
		}); err != nil {
			return err
		}
	}
}

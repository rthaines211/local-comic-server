package archive

import (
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
// unarr reads everything a .cbr turns out to be (RAR up to 4, zip, 7z) except
// RAR 5, which is what WinRAR makes now.
//
// A reader makes do with what it can get of a damaged archive: an end that
// can't be read is taken for the end, and a last page with a wrong checksum is
// shown. walkWholeCBR doesn't.
func walkCBR(path string, visit func(name string, write func(io.Writer) error) error) error {
	return walkArchive(path, false, visit)
}

// walkWholeCBR is walkCBR for when the archive is going to be deleted: it fails
// unless every file in it was handed over, and handed over right.
func walkWholeCBR(path string, visit func(name string, write func(io.Writer) error) error) error {
	return walkArchive(path, true, visit)
}

func walkArchive(path string, whole bool, visit func(name string, write func(io.Writer) error) error) error {
	rar5, err := isRAR5(path)
	if err != nil {
		return fmt.Errorf("opening cbr: %w", err)
	}
	if rar5 {
		return walkRAR5(path, whole, visit)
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

func isRAR5(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var sig [8]byte
	if _, err := io.ReadFull(f, sig[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, err
	}
	return string(sig[:]) == "Rar!\x1a\x07\x01\x00", nil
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

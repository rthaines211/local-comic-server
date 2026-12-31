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
func walkCBR(path string, visit func(name string, write func(io.Writer) error) error) error {
	rar5, err := isRAR5(path)
	if err != nil {
		return fmt.Errorf("opening cbr: %w", err)
	}
	if rar5 {
		return walkRAR5(path, visit)
	}
	a, err := unarr.NewArchive(path)
	if err != nil {
		return fmt.Errorf("opening cbr: %w", err)
	}
	defer a.Close()
	for a.Entry() == nil {
		err := visit(a.Name(), func(w io.Writer) error {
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

func walkRAR5(path string, visit func(name string, write func(io.Writer) error) error) (err error) {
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
		if h.IsDir || h.LinkType != rardecode.LinkTypeNone {
			continue // a link has no contents of its own
		}
		if err := visit(h.Name, func(w io.Writer) error {
			_, err := io.Copy(w, r)
			return err
		}); err != nil {
			return err
		}
	}
}

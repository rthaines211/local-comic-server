package archive

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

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
// A reader makes do with what it can get of a damaged archive. visit can go on
// after write failed, and when the end is missing the error is ErrIncomplete,
// after everything that came before it. walkWholeCBR doesn't make do.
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
	case isZip:
		if z, err := openZip(path); err == nil {
			defer z.Close()
			if z.lost != nil {
				return walkCutZip(z, whole, visit)
			}
		}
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
		if err := a.Entry(); err == io.EOF {
			if !whole && cutRAR4(path) {
				return ErrIncomplete
			}
			return nil
		} else if err != nil {
			return cutOff(whole, fmt.Errorf("reading cbr: %w", err))
		}
		err := visit(a.Name(), func(w io.Writer) error {
			return copyEntry(w, a)
		})
		if err != nil {
			return err
		}
	}
}

// cutOff is what a walk returns when err keeps it from the rest of an archive.
func cutOff(whole bool, err error) error {
	if whole || problemOf(err) != Damaged {
		return err // the drive's fault, or a lock
	}
	return fmt.Errorf("%w: %w", ErrIncomplete, err)
}

// orIncomplete is err, but nil when it only says that the end is missing.
func orIncomplete(err error) error {
	if errors.Is(err, ErrIncomplete) {
		return nil
	}
	return err
}

// cutRAR4 reports whether a RAR 4 ends in the middle of a file, which unarr
// takes for the end.
func cutRAR4(path string) bool {
	if formatOf(path) != isRAR4 {
		return false
	}
	err := listRAR(path, func(*rardecode.FileHeader) bool { return false })
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, rardecode.ErrUnexpectedArcEnd)
}

func walkCutZip(z *zipFile, whole bool, visit func(name string, write func(io.Writer) error) error) error {
	if whole {
		return fmt.Errorf("reading cbr: %w", z.lost)
	}
	for _, f := range z.File {
		if err := visit(f.Name, copyZipFile(f)); err != nil {
			return err
		}
	}
	if z.cut {
		return ErrIncomplete
	}
	return nil
}

// errDamagedFile is the error for a file in an archive that can't be unpacked.
var errDamagedFile = errors.New("damaged")

// wrongChecksum reports whether a file came out of an archive in full, but isn't
// what went in. A picture often shows all the same, with a flaw.
func wrongChecksum(err error) bool { return errors.Is(err, rardecode.ErrBadFileChecksum) }

// showsStill reports whether a page that gave err is worth showing: it came out
// in full, and starts as a picture does. In a solid archive what comes after the
// damage can be noise from its first byte.
func showsStill(start []byte, err error) bool {
	return wrongChecksum(err) && (pictureType(start) != "" || strings.HasPrefix(http.DetectContentType(start), "image/") || len(start) > 12 && string(start[4:8]) == "ftyp")
}

// copyEntry copies the current entry of a and fails if any of it is wrong.
// io.CopyN can't: a.Read says the buffer is full whatever happened, and an error
// in the last piece, where unarr finds the wrong checksum, is dropped.
func copyEntry(w io.Writer, a *unarr.Archive) error {
	buf := make([]byte, 64<<10)
	for left := a.Size(); left > 0; {
		b := buf[:min(left, len(buf))]
		_, bad := a.Read(b)
		if bad != nil && left > len(b) {
			return errDamagedFile
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
		if bad != nil {
			return fmt.Errorf("%w: %w", errDamagedFile, rardecode.ErrBadFileChecksum)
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
			return cutOff(whole, fmt.Errorf("reading cbt: %w", err))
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

// walkPages goes through an archive for its pages and its ComicInfo.xml. save
// keeps one of them, and returns the error it got from write. One that is damaged
// doesn't stop the rest: damaged has the numbers of those pages, in the order
// they came, and errs what was wrong with each. cut says that the end is missing;
// then a damaged last page is the one it was cut in, and left out of pages, the count.
//
// A page over the limit counts as a damaged one. When nothing is named like a
// picture, the pages are what is one by its contents.
func walkPages(path string, save func(name string, info bool, write func(io.Writer) error) error) (pages int, damaged map[int]error, cut bool, err error) {
	return walkPagesUntil(context.Background(), path, save)
}

// walkPagesUntil is walkPages that ends once ctx is done and save returns its error.
func walkPagesUntil(ctx context.Context, path string, save func(name string, info bool, write func(io.Writer) error) error) (pages int, damaged map[int]error, cut bool, err error) {
	pages, damaged, cut, err = walkPagesIf(ctx, path, isImageName, save)
	if pages == 0 && (err == nil || errors.Is(err, errNoPageLeft)) {
		if names, nerr := pagesByContent(path); nerr == nil && len(names) > 0 {
			return walkPagesIf(ctx, path, func(name string) bool { return names[name] }, save)
		}
	}
	return pages, damaged, cut, err
}

var errNoPageLeft = errors.New("cut off before its first page")

func walkPagesIf(ctx context.Context, path string, isPage func(name string) bool, save func(name string, info bool, write func(io.Writer) error) error) (pages int, damaged map[int]error, cut bool, err error) {
	damaged = map[int]error{}
	err = walkCBR(path, func(name string, write func(io.Writer) error) error {
		info := isComicInfo(name)
		if isMacJunk(name) || !info && !isPage(name) {
			return nil
		}
		err := save(name, info, write)
		if err != nil {
			err = fmt.Errorf("reading %s: %w", name, err)
			if problemOf(err) != Damaged && !errors.Is(err, ErrTooLarge) {
				return err
			}
		}
		if !info {
			if err != nil {
				damaged[pages] = err
			}
			pages++
		}
		return nil
	})
	if cut = errors.Is(err, ErrIncomplete); err != nil && !cut {
		return 0, nil, false, err
	}
	if last := damaged[pages-1]; cut && last != nil {
		pages--
		delete(damaged, pages)
		if pages == 0 {
			return 0, nil, false, last
		}
	}
	switch {
	case cut && pages == 0:
		return 0, nil, false, errNoPageLeft
	case pages > 0 && len(damaged) == pages:
		return 0, nil, false, damaged[0]
	case len(damaged) > 0 || cut:
		// unarr can't tell a damaged file from a drive that went away.
		if err := readThrough(ctx, path); err != nil {
			return 0, nil, false, err
		}
	}
	return pages, damaged, cut, nil
}

// readThrough returns the error the drive gives somewhere in a file, if any.
func readThrough(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(untilDone{ctx, io.Discard}, f)
	return err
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
			return cutOff(whole, fmt.Errorf("reading cbr: %w", err))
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
		if err := visit(h.Name, func(w io.Writer) (err error) {
			defer func() { // the next file may be fine
				if p := recover(); p != nil {
					err = fmt.Errorf("%w: %v", errDamagedFile, p)
				}
			}()
			_, err = io.Copy(w, r)
			return err
		}); err != nil {
			return err
		}
	}
}

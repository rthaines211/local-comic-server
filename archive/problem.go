package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"syscall"

	"github.com/nwaples/rardecode/v2"
)

// What can be wrong with a comic's own file, as Problem tells it. They are part
// of the API: see server/problems.go for the words.
const (
	Damaged     = "damaged"
	Locked      = "locked"
	Empty       = "empty"
	TooLarge    = "too_large"
	Unsupported = "unsupported" // packed in a way nothing here reads
	Slow        = "slow"        // gave up on it; it may work another time
	Incomplete  = "incomplete"  // cut off: some pages are missing, the others open
)

var (
	ErrLocked      = errors.New("locked with a password")
	ErrEmpty       = errors.New("no pages in it")
	ErrTooLarge    = errors.New("too large")
	ErrUnsupported = errors.New("packed in a way that can't be read")
	ErrSlow        = errors.New("took too long")
	ErrIncomplete  = errors.New("cut off, so pages are missing")

	errDamagedPage = errors.New("damaged page")
	errTripped     = errors.New("damaged in a way that trips its reader")

	errPDFEngine = errors.New("starting pdfium") // not the file's fault
	errDiskFull  = syscall.ENOSPC
)

// Problem says what is wrong with the comic at path, from the error it gave. It
// is "" when that says nothing about the file: the disk or this server failed.
// Ask first whether the drive still gives the file (a damaged one and one whose
// drive just went away can fail alike).
func Problem(path string, err error) string {
	if err == nil {
		return ""
	}
	if fi, serr := os.Stat(path); serr == nil && fi.Size() == 0 {
		return Empty
	}
	if p := problemOf(err); p != Damaged || errors.Is(err, errDamagedPage) || errors.Is(err, errTripped) {
		return p
	}
	if deeper := lookDeeper(path); deeper != nil {
		return problemOf(deeper)
	}
	return Damaged
}

func problemOf(err error) string {
	is := func(targets ...error) bool {
		for _, t := range targets {
			if errors.Is(err, t) {
				return true
			}
		}
		return false
	}
	var errno syscall.Errno
	switch {
	case is(ErrLocked, ErrEPUBLocked, rardecode.ErrArchiveEncrypted, rardecode.ErrArchivedFileEncrypted, rardecode.ErrBadPassword):
		return Locked
	case is(ErrEmpty):
		return Empty
	case is(ErrTooLarge, rardecode.ErrDictionaryTooLarge):
		return TooLarge
	case is(ErrSlow):
		return Slow
	case is(ErrIncomplete):
		return Incomplete
	case is(ErrUnsupported, ErrEPUBText, zip.ErrAlgorithm, rardecode.ErrMultiVolume, rardecode.ErrUnsupportedDecoder,
		rardecode.ErrUnknownDecoder, rardecode.ErrUnknownVersion, rardecode.ErrUnknownEncryptMethod):
		return Unsupported
	case is(errPDFEngine, context.Canceled), errors.As(err, &errno):
		return ""
	}
	return Damaged
}

// lookDeeper asks another reader what is wrong with an archive that unarr can't
// read, because unarr doesn't say. nil when that finds nothing either.
func lookDeeper(path string) error {
	switch formatOf(path) {
	case isRAR4:
		return listRAR(path, func(*rardecode.FileHeader) bool { return false })
	case is7z:
		return check7zHeader(path)
	case isZip:
		zr, err := openZip(path)
		if err != nil {
			return err
		}
		defer zr.Close()
		if f := firstZipPage(zr.Reader); f != nil {
			return zipPageProblem(f)
		}
	}
	return nil
}

func firstZipPage(zr *zip.Reader) *zip.File {
	for _, f := range zr.File {
		if isImageName(f.Name) && !isMacJunk(f.Name) {
			return f
		}
	}
	return nil
}

// findLock returns ErrLocked when the first page of a RAR 4 or a zip needs a
// password, and nil when it doesn't or that can't be told.
func findLock(path string) error {
	var err error
	switch formatOf(path) {
	case isRAR4:
		err = listLock(path)
	case isZip:
		if zr, zerr := openZip(path); zerr == nil {
			if f := firstZipPage(zr.Reader); f != nil && f.Flags&1 != 0 {
				err = ErrLocked
			}
			zr.Close()
		}
	}
	if err != nil && problemOf(err) == Locked {
		return err
	}
	return nil
}

// listRAR goes through a RAR's list of files until enough says so.
func listRAR(path string, enough func(*rardecode.FileHeader) bool) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("damaged RAR: %v", p)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	r, err := rardecode.NewReader(f, rardecode.MaxDictionarySize(maxRARDictionary))
	if err != nil {
		return err
	}
	for {
		h, err := r.Next()
		if err == io.EOF {
			// Skipping the last file goes past the end when it is cut off.
			if at, err := f.Seek(0, io.SeekCurrent); err == nil && at > fi.Size() {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if err != nil {
			return err
		}
		if h.Encrypted {
			return ErrLocked
		}
		if enough(h) {
			return nil
		}
	}
}

// check7zHeader tells a damaged 7z from one that is fine and was packed in a way
// unarr can't read. The header has checksums, and names the locks used.
func check7zHeader(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var b [32]byte
	if _, err := io.ReadFull(f, b[:]); err != nil {
		return errors.New("cut off")
	}
	le := binary.LittleEndian
	at, size := le.Uint64(b[12:]), le.Uint64(b[20:])
	if crc32.ChecksumIEEE(b[12:]) != le.Uint32(b[8:]) || size > 64<<20 {
		return errors.New("damaged")
	}
	head := make([]byte, size)
	if _, err := f.ReadAt(head, int64(at)+32); err != nil {
		return errors.New("cut off")
	}
	if crc32.ChecksumIEEE(head) != le.Uint32(b[28:]) {
		return errors.New("damaged")
	}
	if bytes.Contains(head, []byte{0x06, 0xf1, 0x07, 0x01}) { // 7zAES
		return ErrLocked
	}
	return ErrUnsupported
}

// zipPageProblem says why a page in a zip can't be read, as far as that shows
// without reading it.
func zipPageProblem(f *zip.File) error {
	if f.Flags&1 != 0 {
		return ErrLocked
	}
	if f.UncompressedSize64 == 0 {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return err // a download with holes in it has zeros here
	}
	return rc.Close()
}

// Inspect looks into a comic without unpacking it: it returns its
// ComicInfo.xml, and an error when the comic can't be read, for Problem. It
// reads little, so it can be asked of every comic in a library, and doesn't
// notice a page that is damaged further on.
func Inspect(path string) (comicInfo []byte, err error) {
	comicInfo, _, err = InspectPages(path)
	return comicInfo, err
}

// InspectPages is Inspect, with how many pages the comic has. That is 0 when it
// can't be told without unpacking: for one that was cut off, in some formats.
func InspectPages(path string) (comicInfo []byte, pages int, err error) {
	defer caught(path, &err)
	f := formatOf(path)
	if f.unpacks(path) {
		return inspectUnpacked(path)
	}
	if f == isZip {
		return inspectZip(path)
	}
	r, err := Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	if r.PageCount() == 0 {
		return r.ComicInfoXML(), 0, ErrEmpty
	}
	return r.ComicInfoXML(), r.PageCount(), nil
}

func inspectZip(path string) ([]byte, int, error) {
	r, err := OpenCBZ(path)
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	if len(r.pages) == 0 && len(r.inner) > 0 {
		return r.comicXML, 0, zipPageProblem(r.inner[0])
	}
	if len(r.pages) == 0 {
		return r.comicXML, 0, ErrEmpty
	}
	if err := zipPageProblem(r.pages[0]); err != nil {
		return r.comicXML, len(r.pages), err
	}
	if r.Incomplete() {
		return r.comicXML, len(r.pages), ErrIncomplete
	}
	return r.comicXML, len(r.pages), nil
}

func inspectUnpacked(path string) ([]byte, int, error) {
	var info details
	hasInfo, pages := false, 0
	// To the end, to count the pages and to see whether it is there.
	err := walkCBR(path, func(name string, write func(io.Writer) error) error {
		switch {
		case isDetails(name) && !hasInfo:
			var b bytes.Buffer
			hasInfo = isComicInfo(name)
			if write(&limitedBuffer{&b}) == nil {
				info.set(name, b.Bytes())
			}
		case isImageName(name) && !isMacJunk(name):
			if pages++; pages == 1 {
				if err := write(new(taste)); err != nil && !errors.Is(err, errFound) {
					return fmt.Errorf("reading %s: %w", name, err)
				}
			}
		}
		return nil
	})
	if errors.Is(err, ErrIncomplete) {
		if pages > 1 {
			return info.xml(), 0, err
		}
		// The one page there can be cut off itself.
		if _, _, _, err := walkPages(path, func(_ string, _ bool, write func(io.Writer) error) error { return write(io.Discard) }); err != nil {
			return info.xml(), 0, err
		}
		return info.xml(), 0, err
	}
	if err != nil {
		return info.xml(), 0, err
	}
	if pages == 0 {
		if err := lookDeeper(path); err != nil && !errors.Is(err, ErrUnsupported) {
			return info.xml(), 0, err // unarr takes a lock for the end
		}
		if names, err := pagesByContent(path); err == nil && len(names) > 0 {
			return info.xml(), len(names), nil
		}
		return info.xml(), 0, ErrEmpty
	}
	return info.xml(), pages, nil
}

// taste takes the start of a page and ends the reading with errFound. Not at the
// first piece: unarr hands one over even when it failed.
type taste struct{ pieces int }

func (t *taste) Write(b []byte) (int, error) {
	if t.pieces++; t.pieces > 1 {
		return 0, errFound
	}
	return len(b), nil
}

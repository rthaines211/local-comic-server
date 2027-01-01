package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// LCS writes a comic anew beside the old one, in a hidden file, and then gives it
// the comic's name. When it is stopped in between, the hidden file stays. The name
// alone doesn't prove whose it is, and a file that someone may still need must not
// go, so AllElsewhere compares what is in it with the comics beside it.

var leftoverName = regexp.MustCompile(`^\.(rewrite|convert)-[0-9]+\.cbz$`)

// IsLeftoverName reports whether LCS gives such a name to a comic it is writing.
func IsLeftoverName(name string) bool { return leftoverName.MatchString(name) }

// AllElsewhere reports whether everything in the half-written comic at path is
// in one of comics too, byte for byte, but for its ComicInfo.xml, which LCS makes
// itself. Nothing is lost then when it is deleted. It is false for a file that
// isn't such a zip, or when anything about it can't be read or isn't clear.
func AllElsewhere(path string, comics []string) bool {
	for _, comic := range comics {
		if heldBy(path, comic) {
			return true
		}
	}
	return false
}

func heldBy(half, comic string) bool {
	f, err := os.Open(half)
	if err != nil {
		return false
	}
	defer f.Close()
	h := &halfZip{r: bufio.NewReaderSize(f, 256<<10)}
	switch formatOf(comic) {
	case isZip:
		return h.inZip(comic)
	case isRAR4, isRAR5, is7z, isTar:
		return h.inArchive(comic)
	}
	return false
}

// halfZip reads the files of a zip from its start, without the list at its end,
// which one that was cut off doesn't have.
type halfZip struct {
	r *bufio.Reader

	name   string
	method uint16
	size   int64 // as packed, -1 when the zip says it only afterwards
}

var errNotSame = errors.New("not the same")

const (
	fileHead = 30 // bytes before a file's name
	deflated = zip.Deflate
)

// next goes to the next file. more is false after the last one, and err is set
// when what follows isn't known.
func (h *halfZip) next() (more bool, err error) {
	head, err := h.r.Peek(fileHead)
	switch {
	case err != nil && err != io.EOF:
		return false, err
	case len(head) == 0:
		return false, nil
	case len(head) < 4:
		if strings.HasPrefix("PK\x03\x04", string(head)) || strings.HasPrefix("PK\x01\x02", string(head)) {
			return false, nil
		}
		return false, errNotSame
	case string(head[:4]) == "PK\x01\x02" || string(head[:4]) == "PK\x05\x06":
		return false, nil // the list of the files
	case string(head[:4]) != "PK\x03\x04":
		return false, errNotSame
	case len(head) < fileHead:
		return false, nil
	}
	le := binary.LittleEndian
	flags := le.Uint16(head[6:])
	h.method = le.Uint16(head[8:])
	h.size = int64(le.Uint32(head[18:]))
	whole := int64(le.Uint32(head[22:]))
	n, extra := int(le.Uint16(head[26:])), int(le.Uint16(head[28:]))
	if flags&1 != 0 || h.method != zip.Store && h.method != deflated || h.size == 1<<32-1 || whole == 1<<32-1 {
		return false, errNotSame
	}
	if flags&8 != 0 && h.size == 0 {
		h.size = -1
	}
	h.r.Discard(fileHead)
	name := make([]byte, n)
	if _, err := io.ReadFull(h.r, name); err != nil {
		return false, onlyCut(err)
	}
	h.name = string(name)
	_, err = h.r.Discard(extra)
	return err == nil, onlyCut(err)
}

// onlyCut is nil for the error of a file that ends too soon.
func onlyCut(err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return nil
	}
	return err
}

// compare reads the file next found and compares it with what, which has size
// bytes. whole is false when the zip ends in it.
func (h *halfZip) compare(what io.Reader, size int64) (whole bool, err error) {
	switch {
	case h.size >= 0 && h.method == deflated:
		return h.sized(what)
	case h.size >= 0:
		size = h.size
		fallthrough
	case h.method == zip.Store:
		return h.ended(samePart(io.LimitReader(h.r, size), what, size))
	}
	in := flate.NewReader(h.r) // which has ReadByte, so that no more is taken than it needs
	defer in.Close()
	return h.ended(samePart(in, what, -1))
}

// sized is compare for a file whose packed size is known.
func (h *halfZip) sized(what io.Reader) (bool, error) {
	packed := &io.LimitedReader{R: h.r, N: h.size}
	in := flate.NewReader(packed)
	defer in.Close()
	whole, err := samePart(in, what, -1)
	if err == nil && whole {
		_, err = io.Copy(io.Discard, packed)
	}
	return whole, err
}

// ended reads what follows a file whose sizes come after it.
func (h *halfZip) ended(whole bool, err error) (bool, error) {
	if err != nil || !whole || h.size >= 0 {
		return whole, err
	}
	for _, n := range []int{16, 24} { // the larger for sizes over 4 GB
		b, err := h.r.Peek(n + 2)
		if err != nil && err != io.EOF {
			return false, err
		}
		if !bytes.HasPrefix(b, []byte("PK\x07\x08")) && len(b) >= 4 {
			return false, errNotSame
		}
		if len(b) < n+2 {
			return false, nil // it ends here
		}
		if string(b[n:]) == "PK" {
			h.r.Discard(n)
			return true, nil
		}
	}
	return false, errNotSame
}

// samePart compares two readers. whole is false when part ended too soon, with
// all of it the same until there; size is how long it should be, -1 when it says
// that itself.
func samePart(part, what io.Reader, size int64) (whole bool, err error) {
	x, y := make([]byte, 64<<10), make([]byte, 64<<10)
	var done int64
	for {
		n, perr := io.ReadFull(part, x)
		m, werr := io.ReadFull(what, y[:n])
		if m != n || !bytes.Equal(x[:n], y[:n]) {
			if werr != nil && werr != io.EOF && werr != io.ErrUnexpectedEOF {
				return false, werr
			}
			return false, errNotSame
		}
		done += int64(n)
		if perr == nil {
			continue
		}
		if size < 0 {
			// flate says io.EOF at its own end, which ReadFull hands on as it is or,
			// with something read, as ErrUnexpectedEOF: ask it again.
			if _, perr = part.Read(x[:1]); perr == io.ErrUnexpectedEOF {
				return false, nil
			} else if perr != io.EOF {
				return false, perr
			}
		} else if done < size {
			return false, nil
		}
		if n, _ := io.ReadFull(what, y[:1]); n > 0 {
			return false, errNotSame // the other is longer
		}
		return true, nil
	}
}

// ownDetails is the name of the file that LCS makes itself. Others like it, in
// folders, came from the comic.
const ownDetails = "ComicInfo.xml"

// nextPage is next, past the details.
func (h *halfZip) nextPage() (more bool, err error) {
	for {
		if more, err = h.next(); err != nil || !more || h.name != ownDetails {
			return more, err
		}
		if more, err = h.skip(); err != nil || !more {
			return false, err
		}
	}
}

// skip passes over the file next found.
func (h *halfZip) skip() (bool, error) {
	const most = 16 << 20
	if h.size >= 0 {
		n, err := io.CopyN(io.Discard, h.r, h.size)
		return n == h.size, onlyCut(err)
	}
	if h.method != deflated {
		return false, errNotSame // no telling where it ends
	}
	in := flate.NewReader(h.r)
	defer in.Close()
	if _, err := io.CopyN(io.Discard, in, most); err == io.ErrUnexpectedEOF {
		return false, nil
	} else if err != io.EOF {
		return false, errNotSame
	}
	return h.ended(true, nil)
}

func (h *halfZip) inZip(comic string) bool {
	zr, err := zip.OpenReader(comic)
	if err != nil {
		return false
	}
	defer zr.Close()
	named := map[string]*zip.File{}
	for _, f := range zr.File {
		if named[f.Name] != nil {
			return false // which of the two?
		}
		named[f.Name] = f
	}
	for {
		more, err := h.nextPage()
		if err != nil || !more {
			return err == nil
		}
		f := named[h.name]
		if f == nil {
			return false
		}
		if f.FileInfo().IsDir() && strings.HasSuffix(h.name, "/") {
			more, err = h.compare(strings.NewReader(""), 0)
		} else {
			var rc io.ReadCloser
			if rc, err = f.Open(); err != nil {
				return false
			}
			more, err = h.compare(rc, int64(f.UncompressedSize64))
			rc.Close()
		}
		if err != nil || !more {
			return err == nil
		}
	}
}

// errEnded stops going through a comic once the half-written one has no more.
var errEnded = errors.New("ended")

// inArchive is for the CBR, CB7 or CBT that was being turned into a CBZ. Its files
// were written in their own order, the details last.
func (h *halfZip) inArchive(comic string) bool {
	err := walkWholeCBR(comic, func(name string, write func(io.Writer) error) error {
		if isMacJunk(name) || strings.EqualFold(filepath.Base(name), "ComicInfo.xml") {
			return nil
		}
		more, err := h.nextPage()
		if err != nil {
			return err
		}
		if !more {
			return errEnded
		}
		if h.name != nameInZip(name) {
			return errNotSame
		}
		pr, pw := io.Pipe()
		wrote := make(chan struct{})
		var werr error
		go func() {
			defer close(wrote)
			defer func() {
				if r := recover(); r != nil {
					werr = errNotSame
					pw.CloseWithError(werr)
				}
			}()
			werr = write(pw)
			pw.CloseWithError(werr)
		}()
		more, err = h.compare(pr, 0)
		pr.CloseWithError(errEnded)
		<-wrote
		if err != nil {
			return err
		}
		if !more {
			return errEnded
		}
		return nil
	})
	if err != nil {
		return errors.Is(err, errEnded)
	}
	more, err := h.nextPage() // all its files were there: nothing else may follow
	return err == nil && !more
}

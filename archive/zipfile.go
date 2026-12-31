package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
)

// zipFile is an open zip. Its list of files is at its end, so a download that
// stopped halfway has none. Then the list is made again from the header that
// each file in it also has in front.
type zipFile struct {
	*zip.Reader
	f    *os.File
	cut  bool  // files are missing after the last one
	lost error // why the zip's own list can't be used; nil when it is
}

func (z *zipFile) Close() error { return z.f.Close() }

// openZip opens a zip to read what there is of it. Of one that was cut off that is
// the files that arrived in full.
func openZip(path string) (*zipFile, error) {
	z, err := openWholeZip(path)
	if err == nil || driveError(err) != nil {
		return z, err
	}
	f, ferr := os.Open(path)
	if ferr != nil {
		return nil, ferr
	}
	if z := rescueZip(f); z != nil {
		z.lost = err
		return z, nil
	}
	f.Close()
	return nil, err
}

// openWholeZip opens a zip that has its list of files.
func openWholeZip(path string) (*zipFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	zr, err := zip.NewReader(f, fi.Size())
	if err != nil {
		f.Close()
		return nil, err
	}
	return &zipFile{Reader: zr, f: f}, nil
}

// zipList is a list of files made by listZip, as it would be at the end of the
// zip if the files stopped at end.
type zipList struct {
	stamp string
	list  []byte
	end   int64
	cut   bool
}

// Making a list can mean reading the whole file, and a comic is opened again
// and again.
var zipLists sync.Map // path -> zipList

// rescueZip opens a zip without a list of files. nil when it holds no whole file.
func rescueZip(f *os.File) *zipFile {
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	stamp := fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())
	var l zipList
	if v, ok := zipLists.Load(f.Name()); ok && v.(zipList).stamp == stamp {
		l = v.(zipList)
	} else {
		if l, err = listZip(f, fi.Size()); err != nil {
			return nil
		}
		l.stamp = stamp
		zipLists.Store(f.Name(), l)
	}
	if l.end == 0 {
		return nil
	}
	zr, err := zip.NewReader(&withList{f, l}, l.end+int64(len(l.list)))
	if err != nil {
		return nil
	}
	return &zipFile{Reader: zr, f: f, cut: l.cut}
}

// withList is the file up to l.end, and then the list.
type withList struct {
	f io.ReaderAt
	l zipList
}

func (w *withList) ReadAt(p []byte, at int64) (n int, err error) {
	if at < w.l.end {
		n, err = w.f.ReadAt(p[:min(int64(len(p)), w.l.end-at)], at)
		if err != nil || n == len(p) {
			return n, err
		}
	}
	m, err := bytes.NewReader(w.l.list).ReadAt(p[n:], at+int64(n)-w.l.end)
	return n + m, err
}

const (
	zipFileHeader = "PK\x03\x04"
	zipListHeader = "PK\x01\x02"
	zipListEnd    = "PK\x05\x06"
	zipDescriptor = "PK\x07\x08"

	maxZipEntry = 1 << 30 // no page is this large; a zip bomb is
)

// listZip goes from file to file through a zip of this size. An error is the
// drive's: a file that isn't whole is only the end.
func listZip(f io.ReaderAt, size int64) (l zipList, err error) {
	le := binary.LittleEndian
	var files int
	var at int64
	l.cut = true
	// The list has 32 bits for a place. What is beyond 4 GB is left out.
	for at+30 <= size && files < 1<<16-1 {
		head := make([]byte, 30)
		if _, err := f.ReadAt(head, at); err != nil {
			return l, err
		}
		if magic := string(head[:4]); magic != zipFileHeader {
			l.cut = magic != zipListHeader && magic != zipListEnd
			break
		}
		flags, method := le.Uint16(head[6:]), le.Uint16(head[8:])
		crc, packed, full := le.Uint32(head[14:]), int64(le.Uint32(head[18:])), int64(le.Uint32(head[22:]))
		nameLen, extraLen := int64(le.Uint16(head[26:])), int64(le.Uint16(head[28:]))
		data := at + 30 + nameLen + extraLen
		if data > size {
			break
		}
		rest := make([]byte, nameLen+extraLen)
		if _, err := f.ReadAt(rest, at+30); err != nil && err != io.EOF {
			return l, err
		}
		name := rest[:nameLen]
		if packed == 1<<32-1 || full == 1<<32-1 {
			packed, full = zip64Sizes(rest[nameLen:])
		}
		// A zip written in one go has the sizes behind the file, not in front.
		if flags&8 != 0 && packed == 0 && !strings.HasSuffix(string(name), "/") {
			var ok bool
			if crc, packed, full, ok, err = measureEntry(io.NewSectionReader(f, data, size-data), method); err != nil {
				return l, err
			} else if !ok {
				break
			}
		}
		if packed < 0 || packed > size-data || full < 0 || full >= 1<<32-1 || data+packed >= 1<<32-1 {
			break
		}

		h := make([]byte, 46, 46+len(name))
		copy(h, zipListHeader)
		h[4], h[5], h[6] = 20, 3, 20
		le.PutUint16(h[8:], flags&^8) // the sizes are here now
		le.PutUint16(h[10:], method)
		copy(h[12:16], head[10:14]) // time and date
		le.PutUint32(h[16:], crc)
		le.PutUint32(h[20:], uint32(packed))
		le.PutUint32(h[24:], uint32(full))
		le.PutUint16(h[28:], uint16(nameLen))
		le.PutUint32(h[42:], uint32(at))
		l.list = append(append(l.list, h...), name...)
		files++
		l.end = data + packed
		if at, err = nextInZip(f, l.end, size); err != nil {
			return l, err
		}
	}
	end := make([]byte, 22)
	copy(end, zipListEnd)
	le.PutUint16(end[8:], uint16(files))
	le.PutUint16(end[10:], uint16(files))
	le.PutUint32(end[12:], uint32(len(l.list)))
	le.PutUint32(end[16:], uint32(l.end))
	l.list = append(l.list, end...)
	return l, nil
}

// nextInZip is where the next header is after a file that ends at end: there, or
// behind the file's descriptor, which comes in four sizes.
func nextInZip(f io.ReaderAt, end, size int64) (int64, error) {
	b := make([]byte, min(28, size-end))
	if _, err := f.ReadAt(b, end); err != nil && err != io.EOF {
		return 0, err
	}
	for _, skip := range []int{0, 16, 24, 12, 20} {
		if skip+4 <= len(b) {
			switch string(b[skip : skip+4]) {
			case zipFileHeader, zipListHeader, zipListEnd:
				return end + int64(skip), nil
			}
		}
	}
	return end, nil
}

// zip64Sizes takes the sizes out of a file's extra fields, or gives -1.
func zip64Sizes(extra []byte) (packed, full int64) {
	le := binary.LittleEndian
	for len(extra) >= 4 {
		id, n := le.Uint16(extra), int(le.Uint16(extra[2:]))
		extra = extra[4:]
		if n > len(extra) {
			break
		}
		if id == 1 && n >= 16 {
			return int64(le.Uint64(extra[8:])), int64(le.Uint64(extra))
		}
		extra = extra[n:]
	}
	return -1, -1
}

// measureEntry finds out how long the file at the start of r is. ok is false
// when it isn't there in full; an error is the drive's.
func measureEntry(r io.Reader, method uint16) (crc uint32, packed, full int64, ok bool, err error) {
	in := &countingReader{r: bufio.NewReaderSize(r, 256<<10)}
	switch method {
	case zip.Deflate:
		sum := crc32.NewIEEE()
		full, err = io.Copy(sum, io.LimitReader(flate.NewReader(in), maxZipEntry))
		if err != nil {
			return 0, 0, 0, false, in.driveErr
		}
		crc, packed, ok = sum.Sum32(), in.n, full < maxZipEntry
		// What the zip says about it counts, so that a damaged page is noticed.
		if b, _ := in.r.Peek(8); len(b) == 8 && string(b[:4]) == zipDescriptor {
			crc = binary.LittleEndian.Uint32(b[4:])
		}
		return crc, packed, full, ok, nil
	case zip.Store:
		// Only the descriptor says where it ends: the one with the right size.
		for in.n < maxZipEntry {
			b, err := in.r.Peek(16)
			if err != nil {
				return 0, 0, 0, false, driveError(err)
			}
			if string(b[:4]) == zipDescriptor && binary.LittleEndian.Uint32(b[8:]) == uint32(in.n) {
				return binary.LittleEndian.Uint32(b[4:]), in.n, in.n, true, nil
			}
			in.ReadByte()
		}
	}
	return 0, 0, 0, false, nil
}

// countingReader is an io.ByteReader, so that flate takes no byte too many.
type countingReader struct {
	r        *bufio.Reader
	n        int64
	driveErr error
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	c.driveErr = driveError(err)
	return n, err
}

func (c *countingReader) ReadByte() (byte, error) {
	b, err := c.r.ReadByte()
	if err == nil {
		c.n++
	} else {
		c.driveErr = driveError(err)
	}
	return b, err
}

// driveError is err when the drive gave it, and nil when the file only ended.
func driveError(err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return err
	}
	return nil
}

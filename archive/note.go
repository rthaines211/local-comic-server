package archive

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/nwaples/rardecode/v2"
)

// The note of an archive (its "comment") isn't a file in it. Scanner groups sign
// their comics there. A 7z and a tar have none.

// maxNote is the longest note a zip can hold.
const maxNote = 1<<16 - 1

var errNote = errors.New("the note on the archive can't be read, and would be lost")

// noteOf is the note on the archive at path, "" for none.
func noteOf(path string) (note string, err error) {
	switch formatOf(path) {
	case isZip:
		z, err := zip.OpenReader(path)
		if err != nil {
			return "", nil // one that only unarr reads, whose note it doesn't give
		}
		defer z.Close()
		return z.Comment, nil
	case isRAR4:
		note, err = rarNote(path, rar4Note)
	case isRAR5:
		note, err = rarNote(path, rar5Note)
	}
	if err == nil && len(note) > maxNote {
		err = errors.New("the note on the archive is too long for a CBZ, and would be lost")
	}
	return note, err
}

func rarNote(path string, read func(*os.File, int64) (string, error)) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	return read(f, fi.Size())
}

const rar4Signature = "Rar!\x1a\x07\x00"

// rar4Note goes through the blocks of a RAR up to 4. The note is a block of its
// own with the name CMT, packed like a file, or before RAR 3 in the first block.
func rar4Note(f *os.File, size int64) (string, error) {
	for at := int64(len(rar4Signature)); at+7 <= size; {
		head := make([]byte, 7)
		if _, err := f.ReadAt(head, at); err != nil {
			return "", err
		}
		kind, flags, n := head[2], binary.LittleEndian.Uint16(head[3:]), int64(binary.LittleEndian.Uint16(head[5:]))
		if n < 7 {
			return "", nil // the walk over the files says what is wrong
		}
		b := make([]byte, n)
		if _, err := f.ReadAt(b, at); err != nil {
			return "", nil
		}
		if kind == 0x73 && flags&2 != 0 && len(b) > 13 {
			return oldRARNote(b[13:])
		}
		var data int64
		if flags&0x8000 != 0 || kind == 0x74 || kind == 0x7a {
			if len(b) < 11 {
				return "", nil
			}
			data = int64(binary.LittleEndian.Uint32(b[7:]))
			if flags&0x100 != 0 && len(b) >= 36 && (kind == 0x74 || kind == 0x7a) {
				data |= int64(binary.LittleEndian.Uint32(b[32:])) << 32
			}
		}
		if data < 0 || data > size {
			return "", nil
		}
		if kind == 0x7a && len(b) >= 35 && bytes.HasPrefix(b[32:], []byte("CMT")) {
			if flags&0x04 != 0 || data > 1<<20 { // locked
				return "", errNote
			}
			packed := make([]byte, data)
			if _, err := f.ReadAt(packed, at+n); err != nil {
				return "", errNote
			}
			b[2] = 0x74 // a file, from here on
			text, err := unpackRARNote(b, packed)
			if err != nil {
				return "", errNote
			}
			if binary.LittleEndian.Uint32(b[28:])&1 != 0 {
				return utf16Note(text), nil
			}
			return trimNote(text), nil
		}
		if kind == 0x7b {
			return "", nil
		}
		at += n + data
	}
	return "", nil
}

// oldRARNote reads the note that RAR 2 puts in its first block.
func oldRARNote(b []byte) (string, error) {
	if len(b) < 13 || b[2] != 0x75 {
		return "", errNote
	}
	n := int(binary.LittleEndian.Uint16(b[5:]))
	if n < 13 || n > len(b) {
		return "", errNote
	}
	unpacked, version, method, sum := b[7:9], b[9], b[10], binary.LittleEndian.Uint16(b[11:])
	packed := b[13:n]
	if method == 0x30 {
		if crc32.ChecksumIEEE(packed)&0xffff != uint32(sum) {
			return "", errNote
		}
		return trimNote(packed), nil
	}
	// The header of a file with the same contents.
	h := make([]byte, 7+25, 7+25+3)
	h[2] = 0x74
	h[4] = 0x80
	binary.LittleEndian.PutUint16(h[5:], uint16(cap(h)))
	binary.LittleEndian.PutUint32(h[7:], uint32(len(packed)))
	copy(h[11:], unpacked)
	h[24], h[25] = version, method
	h[26] = 3
	text, err := unpackRARNote(append(h, "CMT"...), packed)
	// Half of its checksum is known.
	if err != nil && !errors.Is(err, rardecode.ErrBadFileChecksum) || crc32.ChecksumIEEE(text)&0xffff != uint32(sum) {
		return "", errNote
	}
	return trimNote(text), nil
}

// unpackRARNote unpacks a note as the one file of a RAR made for it.
func unpackRARNote(header, packed []byte) (text []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("damaged RAR: %v", p)
		}
	}()
	binary.LittleEndian.PutUint16(header, uint16(crc32.ChecksumIEEE(header[2:])))
	var b bytes.Buffer
	b.WriteString(rar4Signature)
	b.Write([]byte{0xcf, 0x90, 0x73, 0, 0, 13, 0, 0, 0, 0, 0, 0, 0}) // its first block
	b.Write(header)
	b.Write(packed)
	r, err := rardecode.NewReader(&b, rardecode.MaxDictionarySize(maxRARDictionary))
	if err != nil {
		return nil, err
	}
	if _, err := r.Next(); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(r, 1<<20))
}

// rar5Note goes through the blocks of a RAR 5, where the note isn't packed.
func rar5Note(f *os.File, size int64) (string, error) {
	for at := int64(8); at < size; {
		start := make([]byte, min(size-at, 4+10))
		if _, err := f.ReadAt(start, at); err != nil {
			return "", err
		}
		if len(start) < 5 {
			return "", nil
		}
		n, w := binary.Uvarint(start[4:])
		if w <= 0 || n > 2<<20 {
			return "", nil
		}
		b := make([]byte, n)
		if _, err := f.ReadAt(b, at+4+int64(w)); err != nil {
			return "", nil
		}
		next := at + 4 + int64(w) + int64(n)
		bad := false
		num := func() uint64 {
			v, w := binary.Uvarint(b)
			if w <= 0 {
				bad = true
				return 0
			}
			b = b[w:]
			return v
		}
		skip := func(n uint64) {
			if n > uint64(len(b)) {
				bad = true
				return
			}
			b = b[n:]
		}
		kind, flags := num(), num()
		var data uint64
		if flags&1 != 0 {
			num()
		}
		if flags&2 != 0 {
			data = num()
		}
		if bad || data > uint64(size) || kind == 5 {
			return "", nil
		}
		if kind == 4 {
			return "", nil // all of it is locked, which the walk over the files says
		}
		if kind == 3 {
			about := num()
			num() // size
			num() // attributes
			if about&2 != 0 {
				skip(4)
			}
			var sum uint32
			if about&4 != 0 && len(b) >= 4 {
				sum = binary.LittleEndian.Uint32(b)
				skip(4)
			}
			how := num()
			num() // system
			if name := num(); !bad && name == 3 && bytes.HasPrefix(b, []byte("CMT")) {
				if how&0x380 != 0 || data > 1<<20 {
					return "", errNote
				}
				text := make([]byte, data)
				if _, err := f.ReadAt(text, next); err != nil || about&4 != 0 && crc32.ChecksumIEEE(text) != sum {
					return "", errNote
				}
				return trimNote(unmapped(string(text))), nil
			}
		}
		at = next + int64(data)
	}
	return "", nil
}

func utf16Note(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return trimNote(unmapped(string(utf16.Decode(u))))
}

// unmapped puts the bytes back that RAR on Linux and macOS couldn't read as text:
// it keeps them as U+E080 and up, and marks such a note with U+FFFE.
func unmapped(s string) string {
	if !strings.ContainsRune(s, 0xfffe) {
		return s
	}
	var out []byte
	for _, r := range s {
		switch {
		case r == 0xfffe:
		case r >= 0xe080 && r <= 0xe0ff:
			out = append(out, byte(r-0xe000))
		default:
			out = utf8.AppendRune(out, r)
		}
	}
	return string(out)
}

func trimNote[T string | []byte](s T) string { return strings.TrimRight(string(s), "\x00") }

// checkNote is whether the zip at path has the note.
func checkNote(path, note string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	if z.Comment != note {
		return fmt.Errorf("the note on it is %q", z.Comment)
	}
	return nil
}

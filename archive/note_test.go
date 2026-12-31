package archive

import (
	"archive/zip"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const crew = "Scanned by the Made Up Crew\r\nThanks to Müller."

// withOldNote gives a RAR 4 the note that RAR 2 would, unpacked: this has no RAR 2
// to make one with.
func withOldNote(t *testing.T, note string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/rar4.cbr")
	if err != nil {
		t.Fatal(err)
	}
	c := make([]byte, 13, 13+len(note))
	c[2] = 0x75
	binary.LittleEndian.PutUint16(c[5:], uint16(13+len(note)))
	binary.LittleEndian.PutUint16(c[7:], uint16(len(note)))
	c[9], c[10] = 15, 0x30
	binary.LittleEndian.PutUint16(c[11:], uint16(crc32.ChecksumIEEE([]byte(note))))
	c = append(c, note...)
	first := append([]byte{}, b[7:20]...)
	first[3] |= 2
	binary.LittleEndian.PutUint16(first[5:], uint16(13+len(c)))
	binary.LittleEndian.PutUint16(first, uint16(crc32.ChecksumIEEE(first[2:])))
	return append(append(append([]byte(rar4Signature), first...), c...), b[20:]...)
}

// Task 425: the note goes along when a comic becomes a CBZ, and stays when its
// details are written.
func TestConvertKeepsTheNote(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for name, c := range map[string]struct {
		data []byte
		note string
	}{
		"RAR 5":         {read("rar5-note.cbr"), crew},
		"RAR 4":         {read("rar4-note.cbr"), crew},
		"RAR 2":         {withOldNote(t, "Old Crew"), "Old Crew"},
		"RAR 5 without": {read("rar5.cbr"), ""},
		"RAR 4 without": {read("rar4.cbr"), ""},
		"RAR 4 solid":   {read("rar4-solid.cbr"), ""},
		"7z":            {read("copy.cb7"), ""},
	} {
		path := filepath.Join(t.TempDir(), "a.cbr")
		if err := os.WriteFile(path, c.data, 0o644); err != nil {
			t.Fatal(err)
		}
		path, err := ConvertToCbz(path)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err := RewriteComicInfoXML(path, []byte("<ComicInfo><Title>New</Title></ComicInfo>")); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		z, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		if z.Comment != c.note {
			t.Errorf("%s: %q", name, z.Comment)
		}
		z.Close()
	}
}

// A note that can't be read isn't lost either: the comic stays what it is.
func TestConvertLeavesAComicWhoseNoteItCantRead(t *testing.T) {
	for name, change := range map[string]func(b []byte){
		"rar5-note.cbr": func(b []byte) { b[strings.Index(string(b), "Scanned")]++ },
		"rar4-note.cbr": func(b []byte) { b[strings.Index(string(b), "CMT")+20] ^= 0xff },
	} {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		change(b)
		path := filepath.Join(t.TempDir(), "a.cbr")
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ConvertToCbz(path); err == nil || !strings.Contains(err.Error(), "note") {
			t.Errorf("%s: %v", name, err)
		}
		if after, _ := os.ReadFile(path); string(after) != string(b) {
			t.Errorf("%s changed", name)
		}
	}
}

// Nothing in a damaged file ends the server or takes long.
func TestNoteOfADamagedFile(t *testing.T) {
	for _, name := range []string{"rar5-note.cbr", "rar4-note.cbr"} {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "a.cbr")
		for i := 8; i < len(b); i++ {
			for _, x := range []byte{0xff, 0x80, 0x01} {
				c := append([]byte{}, b...)
				c[i] ^= x
				os.WriteFile(path, c, 0o644)
				noteOf(path)
			}
			os.WriteFile(path, b[:i], 0o644)
			noteOf(path)
		}
	}
}

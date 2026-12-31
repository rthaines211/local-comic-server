package archive

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// RewriteComicInfoXML replaces (or inserts) ComicInfo.xml inside a cbz,
// preserving all other entries, also the ComicInfo.xml of other comics packed
// in it: only the one ReadComicInfo gives is replaced. It is written to a temp
// file beside the comic and read back; only one that holds everything takes the
// comic's place, in one step. After any error the comic is as it was.
func RewriteComicInfoXML(cbzPath string, xmlData []byte) error {
	src, err := zip.OpenReader(cbzPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", cbzPath, err)
	}
	defer src.Close()
	before, err := os.Stat(cbzPath)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(cbzPath), ".rewrite-*.cbz")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	// CreateTemp makes the file 0600; keep the original's permissions so the
	// rename doesn't leave the library owner-only.
	if err := keepMode(tmp, cbzPath); err != nil {
		cleanup()
		return err
	}

	var old *zip.File
	for _, f := range src.File {
		if isComicInfo(f.Name) {
			old = f
		}
	}
	zw := zip.NewWriter(tmp)
	if err := zw.SetComment(src.Comment); err != nil { // some taggers keep details there
		cleanup()
		return err
	}
	var kept []*zip.File
	for _, f := range src.File {
		if f == old || strings.EqualFold(f.Name, "ComicInfo.xml") {
			continue
		}
		kept = append(kept, f)
		// Copy the entry's compressed bytes verbatim: inflating and
		// re-deflating every page to swap one XML entry made writeback
		// CPU-bound, and left pages no longer byte-identical.
		if err := zw.Copy(f); err != nil {
			cleanup()
			return err
		}
	}
	w, err := zw.Create("ComicInfo.xml")
	if err != nil {
		cleanup()
		return err
	}
	if _, err := w.Write(xmlData); err != nil {
		cleanup()
		return err
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return err
	}
	// On disk before it takes the comic's place, or a power cut could leave neither.
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if afterRewrite != nil {
		afterRewrite(tmpName)
	}
	err = checkRewritten(tmpName, &src.Reader, kept, xmlData)
	if err == nil {
		if now, serr := os.Stat(cbzPath); serr != nil {
			err = serr
		} else if now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
			err = fmt.Errorf("%s changed while its details were written", cbzPath)
		}
	}
	if err == nil {
		err = os.Rename(tmpName, cbzPath)
	}
	if err != nil {
		os.Remove(tmpName)
		return err
	}
	syncDir(filepath.Dir(cbzPath))
	return nil
}

var afterRewrite func(path string) // tests damage the new file

// checkRewritten reads the new comic back and compares it with the old one: the
// same files with the same bytes in the same order, and the details last. The
// bytes are compared as they are packed, so a page that was damaged all along
// doesn't keep a comic from getting its details.
func checkRewritten(path string, was *zip.Reader, kept []*zip.File, xmlData []byte) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("the comic with its new details isn't right, so the old one stays: "+format, args...)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return fail("%w", err)
	}
	defer zr.Close()
	if len(zr.File) != len(kept)+1 || zr.Comment != was.Comment {
		return fail("%d files became %d", len(kept)+1, len(zr.File))
	}
	for i, f := range kept {
		n := zr.File[i]
		if n.Name != f.Name || n.Method != f.Method || n.CRC32 != f.CRC32 ||
			n.CompressedSize64 != f.CompressedSize64 || n.UncompressedSize64 != f.UncompressedSize64 {
			return fail("%s is different", f.Name)
		}
		a, err := f.OpenRaw()
		if err != nil {
			return fail("%s: %w", f.Name, err)
		}
		b, err := n.OpenRaw()
		if err != nil {
			return fail("%s: %w", f.Name, err)
		}
		if same, err := sameBytes(a, b); err != nil {
			return fail("%s: %w", f.Name, err)
		} else if !same {
			return fail("%s is different", f.Name)
		}
	}
	rc, err := zr.File[len(kept)].Open()
	if err != nil {
		return fail("its details: %w", err)
	}
	defer rc.Close()
	if got, err := io.ReadAll(rc); err != nil {
		return fail("its details: %w", err)
	} else if !bytes.Equal(got, xmlData) {
		return fail("its details are different")
	}
	return nil
}

func sameBytes(a, b io.Reader) (bool, error) {
	x, y := make([]byte, 256<<10), make([]byte, 256<<10)
	for {
		n, aerr := io.ReadFull(a, x)
		m, berr := io.ReadFull(b, y)
		if n != m || !bytes.Equal(x[:n], y[:m]) {
			return false, nil
		}
		for _, err := range []error{aerr, berr} {
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return false, err
			}
		}
		if aerr != nil || berr != nil {
			return true, nil
		}
	}
}

// syncDir puts a new name in dir on disk. Not every disk can (a network share),
// and then its own server sees to it.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// keepMode copies src's permission bits onto f.
func keepMode(f *os.File, src string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	return f.Chmod(fi.Mode().Perm())
}

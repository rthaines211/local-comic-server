package archive

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// ConvertToCbz repacks the .cbr, .cb7 or .cbt at srcPath into a .cbz with the
// same basename, validates the result, deletes the source, and returns the new
// path. A .cbz that is something else inside keeps its name. One-way,
// so everything in the archive comes along byte for byte, also what LCS doesn't
// know (JPEG 2000 pages, a text file); only a Mac's junk files are left out. The
// source stays when any of it can't be read. It is read from the file itself,
// never from pages unpacked earlier: those can be of another file that had the
// name before.
func ConvertToCbz(srcPath string) (string, error) {
	if !CanHoldDetails(srcPath) || IsCBZ(srcPath) {
		return "", fmt.Errorf("not a cbr, cb7 or cbt: %s", srcPath)
	}
	destPath := srcPath
	if !strings.EqualFold(filepath.Ext(srcPath), ".cbz") {
		destPath = strings.TrimSuffix(srcPath, filepath.Ext(srcPath)) + ".cbz"
		if _, err := os.Stat(destPath); err == nil {
			return "", fmt.Errorf("target already exists: %s", destPath)
		}
	}
	before, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp(filepath.Dir(srcPath), ".convert-*.cbz")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // gone already once it got its real name
	defer tmp.Close()
	// CreateTemp makes the file 0600; keep the original's permissions so the
	// rename doesn't leave the library owner-only.
	if err := keepMode(tmp, srcPath); err != nil {
		return "", err
	}
	note, err := noteOf(srcPath)
	if err != nil {
		return "", err
	}
	pages, err := copyToZip(tmp, srcPath, note)
	if err != nil {
		return "", err
	}
	// On disk before the original goes, or a power cut could take both.
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := errors.Join(checkConverted(tmp.Name(), pages), checkNote(tmp.Name(), note)); err != nil {
		return "", fmt.Errorf("validate converted cbz: %w", err)
	}

	if now, err := os.Stat(srcPath); err != nil {
		return "", err
	} else if now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
		return "", fmt.Errorf("%s changed while it was converted", srcPath)
	}
	if err := os.Rename(tmp.Name(), destPath); err != nil {
		return "", err
	}
	if destPath == srcPath {
		return destPath, nil // took its place
	}
	syncDir(filepath.Dir(destPath)) // its name too, before the original goes
	if err := os.Remove(srcPath); err != nil {
		os.Remove(destPath) // or the comic would be there twice
		return "", fmt.Errorf("converted but failed to remove source: %w", err)
	}
	return destPath, nil
}

// copyToZip writes everything in the comic at srcPath to w as a zip with a note, and returns
// the names its pages have there, in reading order.
func copyToZip(w io.Writer, srcPath, note string) (pages []string, err error) {
	type page struct{ was, is string }
	var found []page
	var info []byte
	zw := zip.NewWriter(w)
	if err := zw.SetComment(note); err != nil {
		return nil, err
	}
	err = walkWholeCBR(srcPath, func(name string, write func(io.Writer) error) error {
		if isMacJunk(name) {
			return nil
		}
		if strings.EqualFold(filepath.Base(name), "ComicInfo.xml") {
			if info != nil {
				return errors.New("more than one ComicInfo.xml, and only one would be kept")
			}
			var b bytes.Buffer // goes at the top of the zip, where readers look
			if err := write(&b); err != nil {
				return fmt.Errorf("reading %s: %w", name, err)
			}
			info = b.Bytes()
			return nil
		}
		is := nameInZip(name)
		if is == "" {
			return fmt.Errorf("a file without a name: %q", name)
		}
		if isImageName(name) {
			found = append(found, page{name, is})
		}
		f, err := zw.Create(is)
		if err != nil {
			return err
		}
		if err := write(f); err != nil {
			return fmt.Errorf("reading %s: %w", name, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, errors.New("no pages LCS can show")
	}
	if len(info) > 0 {
		f, err := zw.Create("ComicInfo.xml")
		if err != nil {
			return nil, err
		}
		if _, err := f.Write(info); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return PageLess(found[i].was, found[j].was) })
	for _, p := range found {
		pages = append(pages, p.is)
	}
	return pages, zw.Close()
}

// nameInZip is the name that a file of another archive gets in the zip.
func nameInZip(name string) string {
	return strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(name, `\`, "/")), "/")
}

// checkConverted reads the whole zip back, which checks every file's checksum,
// and sees that its pages are those, in that order.
func checkConverted(zipPath string, pages []string) error {
	r, err := OpenCBZ(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	if !slices.Equal(r.PageNames(), pages) {
		return fmt.Errorf("%d pages became %d, or are in another order", len(pages), r.PageCount())
	}
	for _, f := range r.zr.File {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, rc)
		rc.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	return nil
}

package archive

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// zipOf makes a zip of stored files, each with these flags and this method.
func zipOf(t *testing.T, flags, method uint16, files ...[2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, f := range files {
		h := &zip.FileHeader{Name: f[0], Method: method, Flags: flags, CRC32: crc32.ChecksumIEEE([]byte(f[1])),
			CompressedSize64: uint64(len(f[1])), UncompressedSize64: uint64(len(f[1]))}
		p, err := w.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(p, f[1])
	}
	w.Close()
	return b.Bytes()
}

// problems says what Inspect and Open find wrong with a comic. Open says
// nothing about one with no pages.
func problems(path string) (inspect, open string) {
	_, err := Inspect(path)
	r, oerr := Open(path)
	if oerr == nil {
		if r.PageCount() == 0 {
			_, oerr = Inspect(path)
		} else if rc, _, perr := r.PageAt(0); perr != nil {
			oerr = perr
		} else {
			rc.Close()
		}
		r.Close()
	}
	return Problem(path, err), Problem(path, oerr)
}

func TestProblems(t *testing.T) {
	fixture := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	page := [2]string{"1.jpg", strings.Repeat("page", 50)}
	lockedRAR4 := func(at int, flag byte) []byte { // in the archive's or the first file's flags
		b := rar4(page)
		b[at] |= flag
		head := b[7:20]
		if at > 20 {
			head = b[20 : 20+32+len(page[0])]
		}
		crc := crc32.ChecksumIEEE(head[2:])
		head[0], head[1] = byte(crc), byte(crc>>8)
		return b
	}
	holes := zipOf(t, 0, zip.Store, page, page)
	clear(holes[:30])
	max7z := max7zBytes
	t.Cleanup(func() { max7zBytes = max7z })
	max7zBytes = 1 << 20

	for _, cache := range []string{"", t.TempDir()} {
		useCBRCache(t, cache)
		dir := t.TempDir()
		for name, c := range map[string]struct {
			data []byte
			want string
		}{
			"good.cbz":          {fixture("test.cbz"), ""},
			"good.cbr":          {fixture("rar5.cbr"), ""},
			"solid.cbr":         {fixture("rar5-solid.cbr"), ""},
			"good4.cbr":         {rar4(page), ""},
			"one byte.cbr":      {rar4([2]string{"1.jpg", "x"}), ""},
			"good.cb7":          {fixture("copy.cb7"), ""},
			"good.cbt":          {fixture("ustar.cbt"), ""},
			"zip.cbr":           {zipOf(t, 0, zip.Store, page), ""},
			"0.cbz":             {nil, Empty},
			"0.cbr":             {nil, Empty},
			"0.cb7":             {nil, Empty},
			"0.cbt":             {nil, Empty},
			"0.pdf":             {nil, Empty},
			"0.epub":            {nil, Empty},
			"text.cbz":          {zipOf(t, 0, zip.Store, [2]string{"a.txt", "a"}), Empty},
			"text.cbr":          {rar4([2]string{"a.txt", "a"}), Empty},
			"zeros.cbz":         {make([]byte, 5000), Damaged},
			"zeros.cbr":         {make([]byte, 5000), Damaged},
			"html.cbr":          {[]byte("<html>not found</html>"), Damaged},
			"html.pdf":          {[]byte("<html>not found</html>"), Damaged},
			"html.cb7":          {[]byte("<html>not found</html>"), Damaged},
			"cut.cb7":           {fixture("copy.cb7")[:9000], Damaged},
			"cut.cbt":           {fixture("ustar.cbt")[:1800], Damaged},
			"holes.cbz":         {holes, Damaged},
			"cut4.cbr":          {rar4(page)[:30], Damaged},
			"cut in page 1.cbz": {zipOf(t, 0, zip.Store, page)[:100], Damaged},
			"cut in page 1.cbr": {rar4(page)[:100], Damaged},
			"locked.cbz":        {zipOf(t, 1, zip.Store, page), Locked},
			"zip locked.cbr":    {zipOf(t, 1, zip.Store, page), Locked},
			"locked.cbr":        {fixture("rar5-locked.cbr"), Locked},
			"locked files.cbr":  {fixture("rar5-locked-files.cbr"), Locked},
			"locked4.cbr":       {lockedRAR4(10, 0x80), Locked},
			"locked4f.cbr":      {lockedRAR4(23, 0x04), Locked},
			"locked.cb7":        {fixture("locked.cb7"), Locked},
			"locked files.cb7":  {fixture("locked-files.cb7"), Unsupported}, // its lock can't be seen from outside
			"locked.pdf":        {fixture("locked.pdf"), Locked},
			"odd.cb7":           {fixture("odd.cb7"), Unsupported},
			"odd.cbz":           {zipOf(t, 0, 14, page), Unsupported},
			"large.cb7":         {fixture("copy.cb7"), ""},
		} {
			path := filepath.Join(dir, name)
			write(t, path, c.data)
			if inspect, open := problems(path); inspect != c.want || open != c.want {
				_, err := Inspect(path)
				_, oerr := Open(path)
				t.Errorf("%s: Inspect %q (%v), Open %q (%v), want %q", name, inspect, err, open, oerr, c.want)
			}
		}
		max7zBytes = 1000
		path := filepath.Join(dir, "too large.cb7")
		write(t, path, fixture("copy.cb7"))
		if inspect, open := problems(path); inspect != TooLarge || open != TooLarge {
			t.Errorf("large: %q, %q", inspect, open)
		}
		max7zBytes = 1 << 20
	}
}

// What isn't the file's fault isn't called that.
func TestProblemNotTheFiles(t *testing.T) {
	path := filepath.Join("testdata", "test.cbz")
	for _, err := range []error{
		fmt.Errorf("extracting cbr to disk: %w", &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}),
		&os.PathError{Op: "open", Path: path, Err: syscall.EMFILE},
		&os.PathError{Op: "read", Path: path, Err: syscall.EIO},
		fmt.Errorf("opening pdf: %w", fmt.Errorf("%w: %w", errPDFEngine, errors.New("no memory"))),
	} {
		if p := Problem(path, err); p != "" {
			t.Errorf("%v: %q", err, p)
		}
	}
	if p := Problem(path, fmt.Errorf("%w: %w", ErrPDF, ErrSlow)); p != Slow {
		t.Errorf("slow: %q", p)
	}
}

func TestInspectReadsDetails(t *testing.T) {
	for _, name := range []string{"rar5.cbr", "rar5-solid.cbr", "copy.cb7", "solid.cb7", "ustar.cbt"} {
		path := filepath.Join("testdata", name)
		want, err := ReadComicInfo(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := Inspect(path); err != nil || !bytes.Equal(got, want) || len(got) == 0 {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestInspectCountsPages(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*"))
	if err != nil {
		t.Fatal(err)
	}
	counted := 0
	for _, path := range files {
		_, pages, err := InspectPages(path)
		if err != nil {
			continue
		}
		r, err := Open(path)
		if err != nil {
			continue
		}
		if n := r.PageCount(); pages != n {
			t.Errorf("%s: %d pages, the reader has %d", path, pages, n)
		}
		counted++
		r.Close()
	}
	if counted < 8 {
		t.Errorf("only %d comics counted", counted)
	}
}

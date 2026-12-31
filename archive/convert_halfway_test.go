package archive

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func comicToConvert() []byte {
	var files [][2]string
	for i := range 8 {
		files = append(files, [2]string{fmt.Sprintf("%02d.jpg", i+1), strings.Repeat(fmt.Sprintf("page %d ", i), 3000)})
	}
	return rar4(files...)
}

// The disk fills up at any point of the new file. A limit on how large a file
// may get stands in for the disk: the write fails in the same place, and it needs
// no disk of its own. In a process of its own, because it holds for all of it.
func TestConvertOnAFullDisk(t *testing.T) {
	if limit := os.Getenv("CONVERT_LIMIT"); limit != "" {
		n, _ := strconv.ParseUint(limit, 10, 64)
		var lim syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &lim); err != nil {
			t.Fatal(err)
		}
		lim.Cur = n
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &lim); err != nil {
			t.Fatal(err)
		}
		path, err := ConvertToCbz(os.Getenv("CONVERT_FILE"))
		fmt.Printf("said: %q %v\n", path, err)
		return
	}
	comic := comicToConvert()
	convert := func(limit uint64) (dir, said string) {
		dir = t.TempDir()
		src := filepath.Join(dir, "Saga 001.cbr")
		write(t, src, comic)
		cmd := exec.Command(os.Args[0], "-test.run=^TestConvertOnAFullDisk$")
		cmd.Env = append(os.Environ(), "CONVERT_FILE="+src, fmt.Sprint("CONVERT_LIMIT=", limit))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%d: %v\n%s", limit, err, out)
		}
		return dir, string(out)
	}
	dir, said := convert(10 << 20)
	made, err := os.Stat(filepath.Join(dir, "Saga 001.cbz"))
	if err != nil {
		t.Fatalf("with room: %v\n%s", err, said)
	}
	size := uint64(made.Size())
	for _, limit := range []uint64{0, 1, size / 4, size / 2, size - 200, size - 1} {
		dir, said := convert(limit)
		if !strings.Contains(said, "too large") {
			t.Errorf("%d of %d bytes: %s", limit, size, said)
		}
		if all, _ := os.ReadDir(dir); len(all) != 1 || all[0].Name() != "Saga 001.cbr" {
			t.Errorf("%d of %d bytes: %v is there", limit, size, all)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "Saga 001.cbr")); string(b) != string(comic) {
			t.Errorf("%d of %d bytes: the CBR changed", limit, size)
		}
	}
}

// One byte is wrong, anywhere in the pages.
func TestConvertWithADamagedPage(t *testing.T) {
	useCBRCache(t, t.TempDir())
	whole := comicToConvert()
	for _, at := range []int{len(whole) / 10, len(whole) / 3, len(whole) / 2, len(whole) - 200} {
		bad := append([]byte(nil), whole...)
		bad[at] ^= 0x40
		src := filepath.Join(t.TempDir(), "Saga 001.cbr")
		write(t, src, bad)
		wantKept(t, src, bad)
	}
}

// Another comic has the name already: both stay as they were.
func TestConvertBesideAnotherComic(t *testing.T) {
	useCBRCache(t, t.TempDir())
	dir := t.TempDir()
	src, other := filepath.Join(dir, "Saga 001.cbr"), filepath.Join(dir, "Saga 001.cbz")
	write(t, src, comicToConvert())
	write(t, other, []byte("another one"))
	if _, err := ConvertToCbz(src); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("err = %v", err)
	}
	if b, _ := os.ReadFile(other); string(b) != "another one" {
		t.Error("the other comic changed")
	}
	if b, _ := os.ReadFile(src); string(b) != string(comicToConvert()) {
		t.Error("the CBR changed")
	}
	if all, _ := os.ReadDir(dir); len(all) != 2 {
		t.Errorf("left behind: %v", all)
	}
}

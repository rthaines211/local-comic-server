package server

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// openedIn returns the comics in root's folders that fn opens, by inotify.
func openedIn(t *testing.T, root string, fn func()) (opened []string) {
	t.Helper()
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK)
	if err != nil {
		t.Skip(err)
	}
	defer syscall.Close(fd)
	dirs, _ := filepath.Glob(filepath.Join(root, "*"))
	for _, dir := range dirs {
		if _, err := syscall.InotifyAddWatch(fd, dir, syscall.IN_OPEN); err != nil {
			t.Fatal(err)
		}
	}
	fn()
	buf := make([]byte, 1<<20)
	n, _ := syscall.Read(fd, buf)
	for at := 0; at+syscall.SizeofInotifyEvent <= n; {
		e := (*syscall.InotifyEvent)(unsafe.Pointer(&buf[at]))
		at += syscall.SizeofInotifyEvent
		name := strings.TrimRight(string(buf[at:at+int(e.Len)]), "\x00")
		at += int(e.Len)
		if e.Mask&syscall.IN_ISDIR == 0 && name != "" {
			opened = append(opened, name)
		}
	}
	return opened
}

func TestSecondScanOfUntaggedLibraryOpensNothing(t *testing.T) {
	root := t.TempDir()
	addComics(t, root, "Alpha/Alpha 001.cbz", "Alpha/Alpha 002.cbz", "Beta/Beta 001.cbz", "Gamma/Part One.cbz")
	copyFixture(t, "rar5.cbr", filepath.Join(root, "Rar", "Rar 001.cbr"))
	addDamaged(t, root, 1)
	srv := newTestServer(t)
	if first := openedIn(t, root, func() { mustScan(t, srv, root) }); len(first) == 0 {
		t.Fatal("the first scan opened nothing")
	}
	var warnings int
	if again := openedIn(t, root, func() { warnings = mustScan(t, srv, root).WarningCount }); len(again) > 0 {
		t.Errorf("the second scan opened %v", again)
	}
	if warnings != 1 {
		t.Errorf("%d warnings, want the damaged comic's", warnings)
	}

	// One that changed is read, and only that one.
	tagged(t, root, "Beta/Beta 001.cbz", "")
	for _, name := range openedIn(t, root, func() { mustScan(t, srv, root) }) {
		if name != "Beta 001.cbz" {
			t.Errorf("opened %s", name)
		}
	}
	if s, err := srv.Store.GetSeries("beta"); err != nil || s.Writer != "W" {
		t.Errorf("%+v, %v", s, err)
	}
}

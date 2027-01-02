package main

import (
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/mattn/go-sqlite3"
)

func TestKnownReason(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("x: %w", &fs.PathError{Op: "write", Path: "/a", Err: syscall.ENOSPC}), "The disk is full"},
		{fmt.Errorf("x: %w", sqlite3.Error{Code: sqlite3.ErrFull}), "The disk is full"},
		{fmt.Errorf("x: %v", "database or disk is full"), "The disk is full"},
		{&fs.PathError{Op: "mkdir", Path: "/a/covers", Err: syscall.EACCES}, "(/a/covers)"},
		{fmt.Errorf("x: %w", sqlite3.Error{Code: sqlite3.ErrReadonly}), "isn't allowed"},
		{sqlite3.Error{Code: sqlite3.ErrBusy}, "Another program"},
		{fmt.Errorf("something new"), ""},
	} {
		if got := knownReason(c.err); !strings.Contains(got, c.want) || (c.want == "") != (got == "") {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}

func TestNoRightsInTheLibrarysFolder(t *testing.T) {
	plain := sqlite3.Error{Code: sqlite3.ErrCantOpen}
	dir := t.TempDir()
	if got := orNoRights(dir, plain); got != error(plain) {
		t.Errorf("in a folder that can be written in: %v", got)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if os.Getuid() == 0 {
		t.Skip("root may write everywhere")
	}
	os.Chmod(dir, 0o555)
	defer os.Chmod(dir, 0o755)
	if got := knownReason(orNoRights(dir, plain)); !strings.Contains(got, "isn't allowed") || !strings.Contains(got, "("+dir+")") {
		t.Error(got)
	}
}

// The real program ends with the reason on its last line.
func TestStopReasonIsTheLastLine(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the server")
	}
	bin := filepath.Join(t.TempDir(), "server")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	taken := l.Addr().(*net.TCPAddr).Port

	for name, c := range map[string]struct {
		db, password string
		port         int
		want         string
	}{
		"port":     {"gutter.db", "pw", taken, fmt.Sprintf("Another app uses port %d.", taken)},
		"library":  {"dir.db", "pw", 0, "library file"},
		"password": {"gutter.db", "", taken, "no password"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			os.Mkdir(filepath.Join(dir, "comics"), 0o755)
			os.MkdirAll(filepath.Join(dir, "dir.db"), 0o755)
			cfg := fmt.Sprintf("port: %d\ndb_path: %q\ncomic_dirs: [%q]\n", c.port, filepath.Join(dir, c.db), filepath.Join(dir, "comics"))
			os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(cfg), 0o600)
			cmd := exec.Command(bin, "-config", filepath.Join(dir, "config.yaml"))
			cmd.Env = append(os.Environ(), "GUTTER_PASSWORD="+c.password)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatal("it ended well")
			}
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			_, reason, ok := strings.Cut(lines[len(lines)-1], stopPrefix)
			if !ok || !strings.Contains(reason, c.want) {
				t.Errorf("last line %q, want %q in it", lines[len(lines)-1], c.want)
			}
		})
	}
}

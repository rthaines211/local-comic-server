package system

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestDiskSpace(t *testing.T) {
	s, ok := DiskSpace(t.TempDir())
	if !ok || s.Total <= 0 || s.Free < 0 || s.Free > s.Total {
		t.Errorf("%+v, %v", s, ok)
	}
	if s, ok := DiskSpace(filepath.Join(t.TempDir(), "missing")); ok {
		t.Errorf("a folder that isn't there has %+v", s)
	}
}

func TestPlace(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	diskA, fileA, okA := Place(a)
	diskB, fileB, okB := Place(b)
	if !okA || !okB || diskA != diskB || fileA == fileB || fileA == 0 {
		t.Errorf("a: %d %d %v, b: %d %d %v", diskA, fileA, okA, diskB, fileB, okB)
	}
	if err := os.Rename(a, filepath.Join(dir, "c")); err != nil {
		t.Fatal(err)
	}
	if _, file, ok := Place(filepath.Join(dir, "c")); !ok || file != fileA {
		t.Errorf("renamed it is %d, was %d", file, fileA)
	}
	if _, _, ok := Place(a); ok {
		t.Error("a folder that isn't there has a place")
	}
}

func TestLockWaitsForTheOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	open := func() *os.File {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	one, two := open(), open()
	defer two.Close()
	if err := Lock(one); err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() { got <- Lock(two) }()
	select {
	case err := <-got:
		t.Fatalf("both have it: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	one.Close()
	select {
	case err := <-got:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("closing the file didn't unlock it")
	}
}

func TestAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	for flag, want := range map[int]bool{os.O_APPEND: runtime.GOOS != "windows", 0: false} {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|flag, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if got := Appends(f); got != want {
			t.Errorf("flag %d: %v", flag, got)
		}
		f.Close()
	}
}

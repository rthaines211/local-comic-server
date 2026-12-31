// Package incloud is about files that iCloud Drive, or another cloud, keeps off
// the disk. On a Mac such a file is listed like any other, with its size and
// date, and is downloaded when a program reads it. A scan that reads every comic
// would fetch a whole library, so LCS asks first, and tells macOS to refuse
// instead of downloading: see DownloadNothing.
package incloud

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Err is given for a file that is still being downloaded.
var Err = errors.New("the file is only in the cloud")

// Only reports whether what is in the file or folder at path isn't on this disk.
// It asks without downloading anything.
func Only(path string) bool {
	if Pretend != nil || !possible {
		return Pretend != nil && Pretend(path)
	}
	fi, err := os.Stat(path)
	return err == nil && onlyThere(fi)
}

// OnlyThere is Only for a file that os.Stat was asked about.
func OnlyThere(path string, fi os.FileInfo) bool {
	if Pretend != nil {
		return Pretend(path)
	}
	return onlyThere(fi)
}

// Pretend, when set, says which files are only in a cloud; for tests.
var Pretend func(path string) bool

// Placeholder is the file that .name.icloud stands for: how macOS kept a file
// off the disk until version 14.
func Placeholder(name string) (file string, ok bool) {
	file, dot := strings.CutPrefix(name, ".")
	file, end := strings.CutSuffix(file, ".icloud")
	return file, dot && end && file != ""
}

// Name is what people call the cloud that path is in.
func Name(path string) string {
	_, in, ok := strings.Cut(filepath.ToSlash(path), "/Library/CloudStorage/")
	if !ok {
		return "iCloud"
	}
	// The folder can have someone's address in its name: GoogleDrive-me@example.com.
	in, _, _ = strings.Cut(in, "/")
	in, _, _ = strings.Cut(in, "-")
	switch in {
	case "GoogleDrive":
		return "Google Drive"
	case "Dropbox", "OneDrive", "Box":
		return in
	}
	return "the cloud"
}

// Read makes macOS download the file at path, which is there when it returns; a
// var for tests.
var Read = func(path string) error {
	return allowed(func() error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := f.Read(make([]byte, 1)); err != nil && err != io.EOF {
			return err
		}
		return nil
	})
}

var (
	mu      sync.Mutex
	fetches = map[string]*fetch{} // by path
)

type fetch struct {
	done chan struct{}
	err  error
}

// Fetch sees to it that the file at path is on the disk, for someone who opened
// it. When that takes longer than wait it returns Err, and the download goes on.
func Fetch(path string, wait time.Duration) error {
	if !Only(path) {
		return nil
	}
	mu.Lock()
	f := fetches[path]
	if f == nil {
		f = &fetch{done: make(chan struct{})}
		fetches[path] = f
		go func() {
			f.err = Read(path)
			mu.Lock()
			delete(fetches, path)
			mu.Unlock()
			close(f.done)
		}()
	}
	mu.Unlock()
	select {
	case <-f.done:
		if f.err != nil {
			return errors.Join(Err, f.err)
		}
		return nil
	case <-time.After(wait):
		return Err
	}
}

// ReadDir is os.ReadDir, also for a folder whose list of files is in the cloud:
// that is small, and without it nobody knows what is in it.
func ReadDir(dir string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && refused(err) {
		err = allowed(func() (err error) {
			entries, err = os.ReadDir(dir)
			return err
		})
	}
	return entries, err
}

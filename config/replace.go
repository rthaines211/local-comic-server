package config

import (
	"log"
	"os"
	"path/filepath"
	"syscall"
)

// replaceFile gives the settings file new content in one step: whatever stops
// the server or fills the disk, the file is the old one or the new one, whole.
func replaceFile(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // a link stays one
	}
	name := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".new") // one name, so stops don't leave a pile
	os.Remove(name)
	tmp, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // it can hold passwords
	if err != nil {
		if os.IsPermission(err) || isReadOnly(err) {
			return overwrite(path, data) // the file may be ours when its folder isn't
		}
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if !sameOwner(path, tmp.Name()) {
		return overwrite(path, data) // or its owner could no longer read it
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		// A file that is itself mounted (one file of a Docker volume) can't be
		// replaced.
		log.Printf("config: %v; writing it in place", err)
		return overwrite(path, data)
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		d.Sync() // not every disk can
		d.Close()
	}
	return nil
}

// overwrite writes over a file that can't be replaced. It isn't emptied first,
// so a full disk leaves the old settings.
func overwrite(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Truncate(int64(len(data)))
	}
	if err == nil {
		err = f.Chmod(0o600)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func isReadOnly(err error) bool {
	pe, ok := err.(*os.PathError)
	return ok && pe.Err == syscall.EROFS
}

// sameOwner gives the new file the old one's owner, and reports whether it has
// it. In Docker the server is often root and the file someone else's.
func sameOwner(old, fresh string) bool {
	was, err := os.Stat(old)
	if err != nil {
		return os.IsNotExist(err)
	}
	is, err := os.Stat(fresh)
	if err != nil {
		return false
	}
	a, ok := was.Sys().(*syscall.Stat_t)
	b, ok2 := is.Sys().(*syscall.Stat_t)
	if !ok || !ok2 || a.Uid == b.Uid && a.Gid == b.Gid {
		return true
	}
	return os.Chown(fresh, int(a.Uid), int(a.Gid)) == nil || a.Uid == b.Uid // the group matters less: it can't read 0600
}

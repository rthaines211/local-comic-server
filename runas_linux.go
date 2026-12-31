package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/server"
)

// runAsChosen goes on as the user that PUID and PGID name. Call it before
// anything of the library is opened or made.
func runAsChosen(cfg *config.Config) error {
	uid, gid, set, err := wantedUser(os.Getenv)
	if err != nil {
		return err
	}
	now := os.Geteuid()
	switch {
	case !set:
		if now == 0 && server.InContainer() {
			log.Print("running with full rights. To have files belong to you, set PUID and PGID: docs/DOCKER.md")
		}
		return nil
	case now == uid:
		return nil
	case now != 0:
		log.Printf("PUID isn't used: this container already runs as user %d", now)
		return nil
	}
	dirs, err := ownFolders(cfg)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("making %s: %w", dir, err)
		}
	}
	given, err := giveTo(uid, gid, dirs, cfg.ComicDirs, mountPoints())
	if given > 0 {
		log.Printf("gave %d files and folders of LCS to user %d, group %d", given, uid, gid)
	}
	if err != nil { // some network folders keep their owner; whether it can write there counts
		log.Printf("WARNING: not everything could be given to user %d: %v", uid, err)
	}
	// Groups first: a normal user can't change them.
	if err := syscall.Setgroups([]int{gid}); err != nil {
		return notDropped(uid, err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return notDropped(uid, err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return notDropped(uid, err)
	}
	for _, dir := range dirs {
		if err := canMakeFiles(dir); err != nil {
			return fmt.Errorf("user %d can't write in %s, where LCS keeps its own files. Give that folder to user %d, or choose another PUID: %w", uid, dir, uid, err)
		}
	}
	log.Printf("running as user %d, group %d", uid, gid)
	for _, dir := range notReadable(cfg.ComicDirs) {
		log.Printf("WARNING: user %d isn't allowed to read %s, so no comic in it opens. Choose the PUID and PGID that own your comics", uid, dir)
	}
	return nil
}

func notDropped(uid int, err error) error {
	return fmt.Errorf("the container isn't allowed to go on as user %d. Leave out cap_drop, or leave out PUID and use `user:`: %w", uid, err)
}

func canMakeFiles(dir string) error {
	f, err := os.CreateTemp(dir, ".lcs-may-write-*")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

// giveTo makes uid and gid the owner of everything in dirs that isn't theirs yet.
// It never goes into a comics folder, nor into a drive that is mounted inside,
// unless that is one of dirs: what is there isn't the server's own. A link is
// given, not what it leads to.
func giveTo(uid, gid int, dirs, comics, mounts []string) (given int, failed error) {
	var not []os.FileInfo
	for _, c := range comics {
		if fi, err := os.Stat(c); err == nil {
			not = append(not, fi)
		}
	}
	for _, dir := range dirs {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					failed = err
				}
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil // gone meanwhile
			}
			if d.IsDir() && (path != dir && slices.Contains(mounts, path) ||
				slices.ContainsFunc(not, func(c os.FileInfo) bool { return os.SameFile(c, fi) })) {
				return fs.SkipDir
			}
			if st := fi.Sys().(*syscall.Stat_t); int(st.Uid) == uid && int(st.Gid) == gid {
				return nil
			}
			// A read-only file, such as a data file mounted here, only has to be readable.
			if err := os.Lchown(path, uid, gid); err == nil {
				given++
			} else if !errors.Is(err, syscall.EROFS) && !errors.Is(err, fs.ErrNotExist) {
				failed = err
			}
			return nil
		})
		if err != nil {
			failed = err
		}
	}
	return given, failed
}

// mountPoints is every place where a drive or folder is mounted.
func mountPoints() (at []string) {
	b, _ := os.ReadFile("/proc/self/mountinfo")
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 4 {
			at = append(at, unescapeMount(f[4]))
		}
	}
	return at
}

// unescapeMount undoes how the list writes spaces and the like: \040.
func unescapeMount(s string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(s)
}

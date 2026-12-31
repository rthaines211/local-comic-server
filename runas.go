package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rthaines211/gutter-server/config"
)

// The Docker image starts the server with full rights, because only then can it
// take over what an earlier one left behind. With PUID and PGID set it gives its
// data folder to that user and goes on as that user, so that the files it makes
// are theirs. Without them it stays as it always was, and so does a container
// that Docker already starts as another user (`user:` in compose.yaml).

// wantedUser reads PUID and PGID. set is false when there is no PUID.
func wantedUser(env func(string) string) (uid, gid int, set bool, err error) {
	number := func(name string) (int, error) {
		n, err := strconv.ParseUint(strings.TrimSpace(env(name)), 10, 31)
		if err != nil {
			return 0, fmt.Errorf("%s is %q, and has to be a number. The command id shows yours", name, env(name))
		}
		return int(n), nil
	}
	if env("PUID") == "" {
		if env("PGID") != "" {
			return 0, 0, false, fmt.Errorf("PGID is set without PUID. Set both")
		}
		return 0, 0, false, nil
	}
	if uid, err = number("PUID"); err != nil {
		return 0, 0, false, err
	}
	if gid = uid; env("PGID") != "" {
		if gid, err = number("PGID"); err != nil {
			return 0, 0, false, err
		}
	}
	return uid, gid, true, nil
}

// besideCovers are the folders the server keeps beside its covers, and may be
// drives of their own.
var besideCovers = []string{"cbr_cache", "reading", "enrichment_cache", "metron_cache"}

// ownFolders is where the server keeps its own files.
func ownFolders(cfg *config.Config) ([]string, error) {
	dirs := []string{cfg.Dir(), filepath.Dir(cfg.DBPath), filepath.Join(filepath.Dir(cfg.DBPath), "db-backups"), cfg.CoverDir}
	for _, name := range besideCovers {
		dirs = append(dirs, filepath.Join(filepath.Dir(cfg.CoverDir), name))
	}
	for i, dir := range dirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		if abs == "/" {
			return nil, fmt.Errorf("the settings or the library are in the top folder / itself, so it can't be given to another user. Keep them in a folder of their own, such as /data")
		}
		dirs[i] = abs
	}
	return dirs, nil
}

// notReadable names the comics folders this user may not look into.
func notReadable(dirs []string) (denied []string) {
	for _, dir := range dirs {
		if _, err := os.ReadDir(dir); os.IsPermission(err) {
			denied = append(denied, dir)
		}
	}
	return denied
}

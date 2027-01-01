package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// A new build may change the library file in ways an older one can't read or
// the user doesn't want, so its first start leaves a dated copy in
// <db folder>/db-backups and keeps the last few.
const (
	updateBackupDir  = "db-backups"
	updateBackupKeep = 3
	nightlyKeep      = 7
)

// copyKind is one sort of library copy. Each has its own names and prunes only
// those, so updates can't push the nightly copies out, nor the other way round.
type copyKind struct {
	name   string // <library>-<name>-<stamp>.db
	layout string // of the stamp; sorts by date
	keep   int
}

var (
	updateCopy  = copyKind{"before-update", "2006-01-02-150405", updateBackupKeep}
	nightlyCopy = copyKind{"nightly", "2006-01-02", nightlyKeep}
)

func (k copyKind) prefix(dbPath string) string {
	base := filepath.Base(dbPath)
	return strings.TrimSuffix(base, filepath.Ext(base)) + "-" + k.name + "-"
}

// currentBuild identifies this build. It is the program's own checksum, not a
// version number: the Mac app's builds carry none, and any build may change data.
var currentBuild = sync.OnceValues(func() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
})

// backupBeforeUpdate copies the library file when build isn't the one that last
// opened it. Call it before anything writes. The build is recorded right after
// the copy, before the update's own changes: if those fail and the server is
// started over and over, the retries must not push the good copy out.
//
// A copy that can't be made (a full disk) is returned as copyErr for the log,
// and the server still starts: no library at all is worse than no copy.
func backupBeforeUpdate(db *sql.DB, dbPath, build string, now time.Time) (path string, copyErr, err error) {
	var tables, known int
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(name='last_build'), 0)
		FROM sqlite_master WHERE type='table'`).Scan(&tables, &known); err != nil {
		return "", nil, err
	}
	if known > 0 {
		var last string
		if err := db.QueryRow(`SELECT build FROM last_build`).Scan(&last); err != nil && err != sql.ErrNoRows {
			return "", nil, err
		}
		if last == build {
			return "", nil, nil
		}
	}
	if tables > 0 { // else a library made just now: nothing to keep
		path, copyErr = copyLibrary(db, dbPath, updateCopy, now)
	}

	tx, err := db.Begin()
	if err != nil {
		return path, copyErr, err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS last_build (id INTEGER PRIMARY KEY CHECK (id = 1), build TEXT NOT NULL)`,
		`INSERT OR REPLACE INTO last_build (id, build) VALUES (1, '` + build + `')`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return path, copyErr, err
		}
	}
	return path, copyErr, tx.Commit()
}

// nightlyHour is when a day's copy is due: 3 in the morning, or as soon after
// that as LCS runs and the Mac is awake.
const nightlyHour = 3

// KeepNightlyCopies makes a copy of the library each night, for as long as the
// program runs.
func (s *Store) KeepNightlyCopies(dbPath string) {
	s.mendIndexes(dbPath)
	var asked chan struct{} // someone chose another disk, and waits to see it work
	for {
		now := time.Now()
		if asked != nil && newestNightly(dbPath) == "" {
			now = time.Date(now.Year(), now.Month(), now.Day(), nightlyHour, 0, 0, 0, now.Location())
		}
		if path, err := s.copyTonight(dbPath, now); err != nil {
			log.Printf("store: WARNING: tonight's copy of the library could not be made: %v", err)
		} else if path != "" {
			log.Printf("store: copied the library to %s", path)
		}
		s.copyElsewhere(dbPath)
		if asked != nil {
			close(asked)
		}
		select {
		case <-time.After(time.Hour): // a clock that stops while the Mac sleeps only makes it later
			asked = nil
		case asked = <-s.askElsewhere():
		}
	}
}

// copyTonight makes the day's copy if it's due and not there yet. A library
// with nothing in it isn't copied: when the real one was lost and LCS started a
// new one, a week of those would push the good copies out.
func (s *Store) copyTonight(dbPath string, now time.Time) (string, error) {
	if now.Hour() < nightlyHour {
		return "", nil
	}
	name := nightlyCopy.prefix(dbPath) + now.Format(nightlyCopy.layout) + ".db"
	if _, err := os.Stat(filepath.Join(filepath.Dir(dbPath), updateBackupDir, name)); err == nil {
		return "", nil
	}
	var used bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM series) OR EXISTS (SELECT 1 FROM reading_progress)`).Scan(&used); err != nil || !used {
		return "", err
	}
	day := now.Format(nightlyCopy.layout)
	if s.damageDay == day {
		return "", nil // told already
	}
	if damage := s.checkLibrary(dbPath, now); damage != "" {
		s.damageDay = day
		return "", fmt.Errorf("the library file is damaged: %s", damage)
	}
	return copyLibrary(s.db, dbPath, nightlyCopy, now)
}

// copyLibrary writes a dated copy, checks it and drops the oldest ones of its
// kind. VACUUM INTO, not a file copy: it includes what is still in the -wal
// file. A damaged library fails here, and so can't push a good copy out.
func copyLibrary(db *sql.DB, dbPath string, kind copyKind, now time.Time) (string, error) {
	dir := filepath.Join(filepath.Dir(dbPath), updateBackupDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	prefix := kind.prefix(dbPath)
	final := filepath.Join(dir, prefix+now.Format(kind.layout)+".db")
	tmp := filepath.Join(dir, prefix+"unfinished")
	if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) { // a start cut short left it
		return "", err
	}
	defer os.Remove(tmp)
	if _, err := db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		return "", err
	}
	if err := checkCopy(tmp); err != nil {
		return "", err
	}
	if err := finishCopy(tmp, dbPath); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	if err := pruneCopies(dir, kind, prefix, filepath.Base(final)); err != nil {
		log.Printf("store: removing old library copies: %v", err)
	}
	return final, nil
}

// checkCopy opens a copy and has SQLite read all of it.
func checkCopy(path string) error {
	c, err := sql.Open("sqlite3", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro")
	if err != nil {
		return err
	}
	defer c.Close()
	var said string
	if err := c.QueryRow(`PRAGMA integrity_check(1)`).Scan(&said); err != nil {
		return fmt.Errorf("checking the copy: %w", err)
	}
	if said != "ok" {
		return fmt.Errorf("checking the copy: %s", said)
	}
	return nil
}

// finishCopy gives the copy the library's own permissions and gets it to disk.
func finishCopy(tmp, dbPath string) error {
	info, err := os.Stat(dbPath)
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp, info.Mode().Perm()); err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// pruneCopies keeps the copy just made and the newest others, by the date in
// their names. made is named because a clock that was set back would sort it
// among the old ones. Copies with other names are the user's own.
func pruneCopies(dir string, kind copyKind, prefix, made string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var others []string
	for _, e := range entries {
		stamp, ours := strings.CutPrefix(e.Name(), prefix)
		if !ours || e.Name() == made || !e.Type().IsRegular() {
			continue
		}
		if _, err := time.Parse(kind.layout+".db", stamp); err == nil {
			others = append(others, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(others)))
	for i, name := range others {
		if i < kind.keep-1 {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

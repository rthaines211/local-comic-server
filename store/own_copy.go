package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattn/go-sqlite3"
)

// A backup the user makes and restores. Unlike the copies LCS makes by itself it
// goes where the user says, also onto a network drive, and also comes back on
// another Mac.

var (
	ErrNoLibrary  = errors.New("there is no library yet")
	ErrNotLibrary = errors.New("not a library of LCS")
	ErrInUse      = errors.New("the library is in use")
	ErrSameFile   = errors.New("that is the library itself")
)

// BackUpLibrary writes a checked copy of the library to a file, also while a
// server uses it. Whatever goes wrong, a file already there stays as it was.
func BackUpLibrary(dbPath, to string) error {
	if fi, err := os.Stat(dbPath); os.IsNotExist(err) || err == nil && fi.Size() == 0 {
		return ErrNoLibrary
	} else if err != nil {
		return err
	}
	if sameFile(dbPath, to) {
		return ErrSameFile
	}
	// First beside the library: SQLite can't be trusted to write to a share.
	near := dbPath + ".backing-up"
	if err := os.Remove(near); err != nil && !os.IsNotExist(err) {
		return err
	}
	defer os.Remove(near)
	db, err := openToRead(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`VACUUM INTO ?`, near); err != nil {
		return err
	}
	if err := checkCopy(near); err != nil {
		return err
	}
	unfinished := to + ".unfinished"
	defer os.Remove(unfinished)
	if err := copyFile(near, unfinished); err != nil {
		return err
	}
	if err := sameContent(near, unfinished); err != nil {
		return err
	}
	return os.Rename(unfinished, to)
}

// Restored says what RestoreLibrary did.
type Restored struct {
	Kept   string // where the library it replaced is now; "" when there was none
	Places int    // reading places taken from that one, because they were newer
}

// RestoreLibrary puts a backup in the place of the library, which it keeps
// beside the other copies under a name nothing here removes. With keepPlaces,
// places that library has and that are newer than the backup's stay. No server
// may be using the library. On an error nothing has changed.
func RestoreLibrary(dbPath, backup string, keepPlaces bool, now time.Time) (*Restored, error) {
	if sameFile(dbPath, backup) {
		return nil, ErrSameFile
	}
	fresh := dbPath + ".restoring"
	removeLibrary(fresh)
	defer removeLibrary(fresh)

	// Work on a copy from the start: the backup is never opened for writing.
	if err := copyFile(backup, fresh); err != nil {
		return nil, err
	}
	// Someone's copy of a library in use has its last changes beside it.
	if fi, err := os.Stat(backup + "-wal"); err == nil && fi.Size() > 0 {
		if err := copyFile(backup+"-wal", fresh+"-wal"); err != nil {
			return nil, err
		}
	}
	if err := checkIsLibrary(fresh); err != nil {
		return nil, err
	}

	there, damaged, err := settleLibrary(dbPath)
	if err != nil {
		return nil, err
	}
	r := &Restored{}
	s, err := openStore(fresh, false)
	if err != nil {
		return nil, err
	}
	err = func() error {
		defer s.Close()
		if there && keepPlaces {
			if r.Places, err = s.TakePlaces(dbPath); err != nil {
				return err
			}
		}
		if err := s.CameBack(now, !keepPlaces); err != nil {
			return err
		}
		return inOneFile(s.db)
	}()
	if err != nil {
		return nil, err
	}
	if err := checkCopy(fresh); err != nil {
		return nil, err
	}
	if there {
		if err := finishCopy(fresh, dbPath); err != nil {
			return nil, err
		}
		why := "before-restore"
		if damaged {
			why = "damaged"
		}
		if r.Kept, err = keepReplacedLibrary(dbPath, why, now); err != nil {
			return nil, err
		}
	}
	return r, os.Rename(fresh, dbPath)
}

// settleLibrary makes sure that no server uses the library that is about to be
// replaced, and has all of it in its one file.
func settleLibrary(dbPath string) (there, damaged bool, err error) {
	fi, err := os.Stat(dbPath)
	if os.IsNotExist(err) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if fi.Size() == 0 {
		return true, true, nil
	}
	db, err := sql.Open("sqlite3", fileURI(dbPath)+"?_busy_timeout=2000")
	if err != nil {
		return false, false, err
	}
	defer db.Close()
	err = inOneFile(db)
	if IsDamage(err) {
		return true, true, nil
	}
	return true, false, err
}

// inOneFile ends write-ahead logging, which SQLite only does for the last one
// that has the library open.
func inOneFile(db *sql.DB) error {
	var mode string
	err := db.QueryRow(`PRAGMA journal_mode=DELETE`).Scan(&mode)
	var e sqlite3.Error
	if errors.As(err, &e) && (e.Code == sqlite3.ErrBusy || e.Code == sqlite3.ErrLocked) {
		return ErrInUse
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(mode, "delete") {
		return ErrInUse
	}
	return nil
}

// checkIsLibrary reads all of a file and looks for what every library has.
func checkIsLibrary(path string) error {
	db, err := sql.Open("sqlite3", fileURI(path))
	if err != nil {
		return err
	}
	defer db.Close()
	var said string
	if err := db.QueryRow(`PRAGMA integrity_check(1)`).Scan(&said); err != nil {
		var e sqlite3.Error
		if errors.As(err, &e) && e.Code == sqlite3.ErrNotADB {
			return ErrNotLibrary
		}
		return err
	}
	if said != "ok" {
		return sqlite3.Error{Code: sqlite3.ErrCorrupt}
	}
	var found int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'table' AND name IN ('series', 'issues', 'reading_progress', 'collections')`).Scan(&found); err != nil {
		return err
	}
	if found < 4 {
		return ErrNotLibrary
	}
	return nil
}

func fileURI(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath()
}

func openToRead(path string) (*sql.DB, error) {
	return sql.Open("sqlite3", fileURI(path)+"?mode=ro&_busy_timeout=5000")
}

func sameFile(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

func removeLibrary(path string) {
	for _, end := range []string{"", "-wal", "-shm", "-journal"} {
		if err := os.Remove(path + end); err != nil && !os.IsNotExist(err) {
			log.Printf("store: %v", err)
		}
	}
}

// sameContent reads a copy back: a share can say it wrote what it didn't.
func sameContent(a, b string) error {
	sum := func(path string) (string, error) {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		h := sha256.New()
		_, err = io.Copy(h, f)
		return string(h.Sum(nil)), err
	}
	x, err := sum(a)
	if err != nil {
		return err
	}
	y, err := sum(b)
	if err != nil {
		return err
	}
	if x != y {
		return fmt.Errorf("%s didn't come over whole", filepath.Base(b))
	}
	return nil
}

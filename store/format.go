package store

import (
	"database/sql"
	"fmt"
	"time"
)

// libraryFormat numbers what a library file can hold. Raise it by one with the
// first change to it after a release: a table, a column, or something `once`
// does to the rows. TestLibraryFormatIsRaised says when that was forgotten. An
// older LCS that finds a higher number than its own stops and changes nothing:
// it wouldn't know of what is new there, and could drop it.
//
// LCS 1.3.0 and before know nothing of this number, and open any library.
const libraryFormat = 1

// ProgramVersion is what a library is told about the LCS that uses it, for the
// message of an older one. The program sets it before it opens the library.
var ProgramVersion = "dev"

// NewerLibrary is a library that a newer LCS used last.
type NewerLibrary struct {
	Version string // of that LCS, "" when it isn't known
}

func (n NewerLibrary) Error() string {
	return fmt.Sprintf("the library was last used by a newer LCS (%s)", n.Version)
}

// CheckFormat returns NewerLibrary when this LCS must leave the library alone.
// It changes nothing. A file that can't be read isn't its concern.
func CheckFormat(dbPath string) error {
	db, err := openToRead(dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()
	var format int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&format); err != nil || format <= libraryFormat {
		return nil
	}
	var by NewerLibrary
	db.QueryRow(`SELECT version FROM last_version`).Scan(&by.Version)
	return by
}

// noteFormat says in the library which LCS uses it from now on. It comes before
// that LCS's own changes, so that a start cut short can't leave some of them in a
// library that an older one would take.
func noteFormat(db *sql.DB, now time.Time) error {
	var was string
	var format, known int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&format); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'last_version'`).Scan(&known); err != nil {
		return err
	}
	if known > 0 {
		if err := db.QueryRow(`SELECT version FROM last_version`).Scan(&was); err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	if format == libraryFormat && was == ProgramVersion {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS last_version
		(id INTEGER PRIMARY KEY CHECK (id = 1), version TEXT NOT NULL, since INTEGER NOT NULL)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO last_version (id, version, since) VALUES (1, ?, ?)`, ProgramVersion, now.UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, libraryFormat)); err != nil {
		return err
	}
	return tx.Commit()
}

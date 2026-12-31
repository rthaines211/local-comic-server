package store

import (
	"database/sql"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Damage to the library file is looked for each night, before the night's copy
// is made: found late, the good copies would have made way for damaged ones.
// Putting a good copy back takes a start (RecoverLibrary), and when is up to the
// user, so it is told as a notice. That one is kept in memory: it can't be
// counted on that a damaged file takes it, and after a start it is no longer
// true.

const (
	NoticeDamage = "library_damage_found"
	damageNotice = 0 // its id; those in the table start at 1
)

// checkLibrary looks through the library file and mends what it can. It returns
// what is wrong that only a start can put right, or "".
func (s *Store) checkLibrary(dbPath string, now time.Time) string {
	damage := libraryDamage(dbPath)
	if damage == "" {
		s.damage.Store(nil)
		s.mendIndexes(dbPath)
		return ""
	}
	log.Printf("store: WARNING: the library file is damaged: %s", damage)
	n := Notice{ID: damageNotice, Kind: NoticeDamage, At: now, Title: "LCS's library file is damaged"}
	made, ok := newestGoodCopy(dbPath)
	if ok {
		n.Text = fmt.Sprintf("Restart the server, and LCS goes back to its good copy from %s and keeps your newer reading places. "+
			"Other changes made after that may be missing, so don't wait long. Your comics aren't touched.", made.Format("January 2 at 3:04 PM"))
	} else {
		n.Text = "There's no good copy of it. At the next start LCS makes a new library from your comics and saves the reading places it can. " +
			"Matches and collections have to be made again. Your comics aren't touched."
	}
	s.damage.Store(&n)
	return damage
}

func newestGoodCopy(dbPath string) (made time.Time, ok bool) {
	for _, c := range libraryCopies(dbPath) {
		if err := checkCopy(c.path); err != nil {
			log.Printf("store: the copy %s can't be used: %v", c.path, err)
			continue
		}
		return c.made, true
	}
	return time.Time{}, false
}

var indexTrouble = regexp.MustCompile(`(?:missing from index|wrong # of entries in index) (\S+)$`)

// mendIndexes makes an index again that doesn't agree with its table. Searches
// then miss things, though all of them are there.
func (s *Store) mendIndexes(dbPath string) {
	bad := brokenIndexes(dbPath)
	for _, name := range bad {
		if _, err := s.db.Exec(`REINDEX "` + strings.ReplaceAll(name, `"`, `""`) + `"`); err != nil {
			log.Printf("store: WARNING: the index %s is damaged and can't be made again: %v", name, err)
			continue
		}
		log.Printf("store: the index %s was damaged and is made again", name)
	}
}

func brokenIndexes(dbPath string) (names []string) {
	db, err := sql.Open("sqlite3", readOnlyURI(dbPath))
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(`PRAGMA integrity_check(1000)`)
	if err != nil {
		log.Printf("store: checking the library's indexes: %v", err)
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		if rows.Scan(&line) != nil {
			break
		}
		if m := indexTrouble.FindStringSubmatch(line); m != nil && !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	return names
}

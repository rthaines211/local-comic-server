package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-sqlite3"
)

// A damaged library file must not keep LCS from starting: the app that runs it
// would start it again and again. RecoverLibrary puts the newest good copy in
// its place and always keeps the damaged file.

// Recovery says what RecoverLibrary did about a damaged library file.
type Recovery struct {
	Damage   string    // what SQLite said
	Kept     string    // where the damaged file is now
	Copy     string    // the copy LCS went back to; "" when there was no good one
	CopyMade time.Time // when that copy was made
}

// IsDamage reports whether an error means that the file itself is broken, and
// not that it is busy, away or not allowed.
func IsDamage(err error) bool {
	var e sqlite3.Error
	return errors.As(err, &e) && (e.Code == sqlite3.ErrCorrupt || e.Code == sqlite3.ErrNotADB)
}

// IsDiskFull reports whether SQLite had no room to write.
func IsDiskFull(err error) bool {
	var e sqlite3.Error
	return errors.As(err, &e) && e.Code == sqlite3.ErrFull
}

// RecoverLibrary checks the library file and returns nil when nothing is wrong
// with it. Call it before NewStore, with nothing else using the file. When it
// returns an error the damaged file is still where it was.
func RecoverLibrary(dbPath string, now time.Time) (*Recovery, error) {
	fi, err := os.Stat(dbPath)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, nil // a new library, or NewStore says what's wrong
	}
	copies := libraryCopies(dbPath)
	damage := ""
	if fi.Size() == 0 {
		// SQLite takes an empty file for a new library. With copies of the one
		// that was here, it isn't.
		if len(copies) == 0 {
			return nil, nil
		}
		damage = "the file is empty"
	} else if damage = libraryDamage(dbPath); damage == "" {
		return nil, nil
	}
	log.Printf("store: WARNING: the library file is damaged: %s", damage)

	r := &Recovery{Damage: damage}
	fresh := dbPath + ".restoring"
	defer os.Remove(fresh)
	for _, c := range copies {
		if err := CheckFormat(c.path); err != nil { // made before LCS went back a version
			log.Printf("store: the copy %s can't be used: %v", c.path, err)
			continue
		}
		if err := checkCopy(c.path); err != nil {
			log.Printf("store: the copy %s can't be used: %v", c.path, err)
			continue
		}
		if err := copyFile(c.path, fresh); err != nil {
			return nil, fmt.Errorf("the library file is damaged (%s), and its copy %s could not be put back: %w", damage, c.path, err)
		}
		if err := checkCopy(fresh); err != nil {
			log.Printf("store: the copy %s didn't come over well: %v", c.path, err)
			continue
		}
		if err := finishCopy(fresh, dbPath); err != nil {
			return nil, err
		}
		r.Copy, r.CopyMade = c.path, c.made
		break
	}

	if r.Kept, err = keepReplacedLibrary(dbPath, "damaged", now); err != nil {
		return nil, fmt.Errorf("the library file is damaged (%s), and could not be kept: %w", damage, err)
	}
	if r.Copy == "" {
		return r, os.Remove(dbPath) // Kept has it; NewStore makes a new one
	}
	return r, os.Rename(fresh, dbPath)
}

// notDamage are lines of a check that are about what a row holds, not about the
// file being broken.
var notDamage = []string{"NULL value in ", "CHECK constraint failed ", "NUMERIC value in ", "TEXT value in ", "non-unique entry in "}

// libraryDamage has SQLite look through the file; "" when it is sound, or when
// the trouble is something else, which NewStore then reports.
func libraryDamage(path string) string {
	// Read-only: closing the last writer would change the file and drop its -wal.
	db, err := sql.Open("sqlite3", readOnlyURI(path))
	if err != nil {
		return ""
	}
	defer db.Close()
	rows, err := db.Query(`PRAGMA quick_check(100)`)
	if err != nil {
		if IsDamage(err) {
			return err.Error()
		}
		return ""
	}
	defer rows.Close()
next:
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			break
		}
		if line == "ok" {
			return ""
		}
		if indexTrouble.MatchString(line) {
			continue // all is there: mendIndexes puts it right
		}
		for _, p := range notDamage {
			if strings.HasPrefix(line, p) {
				continue next
			}
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "*** in database main ***"))
		first, _, _ := strings.Cut(line, "\n")
		return first
	}
	if err := rows.Err(); IsDamage(err) {
		return err.Error()
	}
	return ""
}

func readOnlyURI(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&_busy_timeout=5000"
}

type libraryCopy struct {
	path string
	made time.Time
}

// libraryCopies lists the copies LCS made of this library, newest first.
func libraryCopies(dbPath string) []libraryCopy {
	dir := filepath.Join(filepath.Dir(dbPath), updateBackupDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []libraryCopy
	for _, e := range entries {
		for _, kind := range []copyKind{updateCopy, nightlyCopy} {
			stamp, ours := strings.CutPrefix(e.Name(), kind.prefix(dbPath))
			if !ours || !e.Type().IsRegular() {
				continue
			}
			day, err := time.ParseInLocation(kind.layout+".db", stamp, time.Local)
			if err != nil {
				continue
			}
			made := day
			// A nightly copy's name has no time of day; its file does, unless it
			// was moved about since.
			if fi, err := e.Info(); err == nil && kind == nightlyCopy {
				if m := fi.ModTime(); m.After(day) && m.Before(day.AddDate(0, 0, 1)) {
					made = m
				}
			}
			out = append(out, libraryCopy{filepath.Join(dir, e.Name()), made})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].made.After(out[j].made) })
	return out
}

// keepReplacedLibrary gives the library file that another one is about to
// replace, with what SQLite had beside it, a name in the copies' folder that nothing here ever removes. The file itself
// also stays in its place until the good one replaces it, so that a start cut
// short in between finds it again, and not gone.
func keepReplacedLibrary(dbPath, why string, now time.Time) (string, error) {
	dir := filepath.Join(filepath.Dir(dbPath), updateBackupDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	base := filepath.Base(dbPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base)) + "-" + why + "-" + now.Format("2006-01-02-150405")
	kept := filepath.Join(dir, stem+".db")
	for n := 2; ; n++ {
		if _, err := os.Lstat(kept); os.IsNotExist(err) {
			break
		}
		kept = filepath.Join(dir, fmt.Sprintf("%s-%d.db", stem, n))
	}
	// A second name for the same file needs no room on a full disk.
	if err := os.Link(dbPath, kept); err != nil {
		if err := copyFile(dbPath, kept); err != nil {
			os.Remove(kept)
			return "", err
		}
	}
	for _, end := range []string{"-wal", "-shm"} {
		// Left behind, they would be read as part of the good copy.
		if err := os.Rename(dbPath+end, kept+end); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	return kept, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// TakePlaces brings over the reading places that a damaged library file still
// gives and that are newer than the ones here. It reads up to the damage from
// both ends, and changes nothing in that file.
func (s *Store) TakePlaces(damaged string) (int, error) {
	old, err := sql.Open("sqlite3", "file:"+(&url.URL{Path: damaged}).EscapedPath()+"?mode=ro")
	if err != nil {
		return 0, err
	}
	defer old.Close()
	found := map[string]Progress{}
	latest := time.Now().Add(24 * time.Hour)
	for _, order := range []string{"ASC", "DESC"} {
		rows, err := old.Query(`SELECT comic_id, current_page, total_pages, updated_at, read_at FROM reading_progress ORDER BY rowid ` + order)
		if err != nil {
			continue
		}
		for rows.Next() {
			var p Progress
			if rows.Scan(&p.ComicID, &p.CurrentPage, &p.TotalPages, &p.UpdatedAt, &p.ReadAt) != nil {
				continue // rubbish in one row
			}
			if soundPlace(p, latest) {
				found[p.ComicID] = p
			}
		}
		done := rows.Err() == nil
		rows.Close()
		if done {
			break
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	taken := 0
	for _, p := range found {
		res, err := tx.Exec(`
			INSERT INTO reading_progress (comic_id, current_page, total_pages, updated_at, read_at)
			SELECT ?1, ?2, ?3, ?4, ?5 WHERE NOT EXISTS (SELECT 1 FROM unread_marks
				WHERE comic_id = ?1 AND at >= COALESCE(?5, CAST(strftime('%s', ?4) AS INTEGER) * 1000))
			ON CONFLICT(comic_id) DO UPDATE SET
				current_page = excluded.current_page,
				total_pages = excluded.total_pages,
				updated_at = excluded.updated_at,
				read_at = excluded.read_at
			WHERE COALESCE(excluded.read_at, CAST(strftime('%s', excluded.updated_at) AS INTEGER) * 1000) > `+placeTime,
			p.ComicID, p.CurrentPage, p.TotalPages, p.UpdatedAt.UTC().Format("2006-01-02 15:04:05"), p.ReadAt)
		if err != nil {
			return 0, err
		}
		if n, err := res.RowsAffected(); err == nil {
			taken += int(n)
		}
	}
	return taken, tx.Commit()
}

// soundPlace reports whether a row from a damaged file can be a reading place.
func soundPlace(p Progress, latest time.Time) bool {
	return p.ComicID != "" && len(p.ComicID) < 4096 && utf8.ValidString(p.ComicID) &&
		strings.IndexFunc(p.ComicID, unicode.IsControl) < 0 &&
		p.TotalPages > 0 && p.CurrentPage >= 0 && p.CurrentPage <= p.TotalPages &&
		p.UpdatedAt.Year() >= 2000 && p.UpdatedAt.Before(latest) &&
		(p.ReadAt == nil || *p.ReadAt > 0 && *p.ReadAt < latest.UnixMilli())
}

// LibraryFolders lists the folders that hold the series listed now.
func (s *Store) LibraryFolders() ([]string, error) {
	based, err := s.seriesRoots()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, b := range based {
		if !seen[b.root] {
			seen[b.root] = true
			out = append(out, b.root)
		}
	}
	spread, err := s.SpreadSeries()
	if err != nil {
		return nil, err
	}
	for root := range spread {
		if !seen[root] {
			out = append(out, root)
		}
	}
	sort.Strings(out)
	return out, nil
}

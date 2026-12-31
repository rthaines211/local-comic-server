package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/config"
	"github.com/rthaines211/gutter-server/store"
)

// openLibrary opens the library file, after putting a good copy in the place of
// a damaged one. What was done is logged and left as a notice for the user.
func openLibrary(cfg *config.Config, now time.Time) (*store.Store, error) {
	if d := cfg.Damage; d != nil {
		log.Printf("config: WARNING: the settings file %s is damaged: %v", cfg.Path(), d.Err)
		log.Printf("config: starting with normal settings, and these from the file: %s", strings.Join(d.Read, ", "))
		if d.Kept != "" {
			log.Printf("config: the damaged settings file is kept in %s", d.Kept)
		} else {
			log.Printf("config: WARNING: the damaged settings file could not be copied: %v", d.KeepErr)
		}
		if !d.Has("db_path") {
			// Normally the library is beside the settings. Better that one than
			// a new empty one wherever this was started.
			if beside := filepath.Join(cfg.Dir(), filepath.Base(cfg.DBPath)); !isFile(cfg.DBPath) && isFile(beside) {
				cfg.UseLibraryFile(beside)
			}
		}
	}

	if err := store.CheckFormat(cfg.DBPath); err != nil {
		return nil, err // before anything looks for damage and mends it
	}
	rec, err := store.RecoverLibrary(cfg.DBPath, now)
	if err != nil {
		return nil, err
	}
	db, err := store.NewStore(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	notice := func(n store.Notice) {
		if err := db.AddNotice(n); err != nil {
			log.Printf("store: noting %q: %v", n.Title, err)
		}
	}
	if rec != nil {
		places, err := db.TakePlaces(rec.Kept)
		if err != nil {
			log.Printf("store: reading places from the damaged library: %v", err)
		}
		if err := db.CameBack(now, false); err != nil { // the copy doesn't know what came since
			log.Printf("store: %v", err)
		}
		n := libraryNotice(rec, places, now)
		log.Printf("store: WARNING: %s. %s", n.Title, n.Text)
		notice(n)
	}
	if d := cfg.Damage; d != nil && d.New {
		notice(store.Notice{Kind: store.NoticeSettings, At: now,
			Title: "LCS's settings file was damaged",
			Text: "LCS started with normal settings where it couldn't read yours, so check them in Settings. " +
				"The damaged file is kept in " + d.Kept + "."})
	}
	return db, nil
}

func libraryNotice(rec *store.Recovery, places int, now time.Time) store.Notice {
	n := store.Notice{Kind: store.NoticeLibrary, At: now, Title: "LCS's library file was damaged"}
	var b strings.Builder
	if rec.Copy != "" {
		fmt.Fprintf(&b, "LCS went back to its copy from %s. Changes made after that may be missing.", rec.CopyMade.Format("January 2 at 3:04 PM"))
	} else {
		b.WriteString("There was no good copy to go back to, so LCS made a new library from your comics. Matches and collections have to be made again.")
	}
	switch {
	case places == 1:
		b.WriteString(" One reading place was saved from the damaged file.")
	case places > 1:
		fmt.Fprintf(&b, " %d reading places were saved from the damaged file.", places)
	}
	fmt.Fprintf(&b, " Your comics weren't touched. The damaged file is kept in %s.", rec.Kept)
	n.Text = b.String()
	return n
}

// foldersAfterDamage gives the comics folders when the settings file no longer
// says: those the listed series are in. The default would be another library,
// and the first scan would take every series out.
func foldersAfterDamage(cfg *config.Config, db *store.Store) {
	if cfg.Damage == nil || cfg.Damage.Has("comic_dirs") {
		return
	}
	dirs, err := db.LibraryFolders()
	if err != nil {
		log.Printf("config: finding the comics folders: %v", err)
		return
	}
	if len(dirs) > 0 {
		cfg.UseComicDirs(dirs)
		log.Printf("config: comics folders taken from the library: %v", dirs)
	}
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

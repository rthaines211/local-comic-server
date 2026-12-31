package server

import (
	"log"
	"os"
	"slices"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// The one-time passes that move stored page numbers: when pages switched from
// byte order to natural order, and when a Mac's junk files stopped counting as
// pages.
const (
	pageOrderMigration = "natural_page_order"
	junkPageMigration  = "mac_junk_pages"
)

// MigratePageOrder moves stored page numbers (progress, bookmarks, chapters,
// page flags) to each page's index now, once per database.
func (s *Server) MigratePageOrder() {
	// Pages are served in the new numbering from this start on, whether or not
	// the passes can finish today.
	for _, name := range []string{pageOrderMigration, junkPageMigration} {
		if _, err := s.Store.MigrationStart(name); err != nil {
			log.Printf("page order: %v", err)
			return
		}
	}
	// The first pass goes straight to the numbering without junk, and marks the
	// comics it did so that the second leaves them alone.
	s.movePages(pageOrderMigration, archive.PageOrderMap)
	s.movePages(junkPageMigration, archive.JunkPageMap)
}

// movePages runs one pass. It opens only
// comics with stored page numbers and reads entry names only. Comics whose
// file is gone are skipped; if the library is unavailable, or a comic can't be
// read or written, the pass stays unfinished and the next start retries it
// with the first start's cutover (finished comics carry their own marker and
// are not redone).
func (s *Server) movePages(migration string, pageMap func([]string) []int) {
	if done, err := s.Store.MigrationDone(migration); err != nil || done {
		if err != nil {
			log.Printf("page order: %v", err)
		}
		return
	}
	ids, err := s.Store.PageDataComicIDs()
	if err != nil {
		log.Printf("page order: %v", err)
		return
	}
	if len(ids) > 0 {
		for _, root := range s.ComicDirs {
			if store.RootOffline(root) {
				log.Printf("page order: library %s is offline, will retry next start", root)
				return
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) == 0 {
				log.Printf("page order: library %s not available, will retry next start", root)
				return
			}
		}
	}
	cutover, err := s.Store.MigrationStart(migration)
	if err != nil {
		log.Printf("page order: %v", err)
		return
	}
	remapped, skipped, failed := 0, 0, 0
	for _, id := range ids {
		path, err := s.resolveComicPath(id)
		if err != nil {
			log.Printf("page order: skip %s: %v", id, err)
			skipped++
			continue
		}
		names, err := archive.ImageEntryNames(path)
		if err != nil {
			log.Printf("page order: %s: %v (will retry next start)", path, err)
			failed++
			continue
		}
		m := pageMap(names)
		if m == nil {
			continue
		}
		keys := []string{migration + ":" + id}
		if slices.ContainsFunc(m, func(i int) bool { return i < 0 }) { // it had junk
			if migration != junkPageMigration {
				keys = append(keys, junkPageMigration+":"+id)
			}
			os.RemoveAll(s.pageThumbDir(id)) // kept by page number
		}
		if err := s.Store.RemapPages(id, m, cutover, keys...); err != nil {
			log.Printf("page order: %s: %v (will retry next start)", path, err)
			failed++
			continue
		}
		remapped++
	}
	log.Printf("page order: %s: remapped %d comics (%d gone, %d failed)", migration, remapped, skipped, failed)
	if failed > 0 {
		return
	}
	if err := s.Store.MarkMigrationDone(migration); err != nil {
		log.Printf("page order: %v", err)
	}
}

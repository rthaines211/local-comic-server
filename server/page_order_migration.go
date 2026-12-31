package server

import (
	"log"
	"os"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// Page numbers have changed four times: when pages went from byte order to
// natural order, when a Mac's junk files stopped counting as pages, when a page
// named cover went to the front, and when more kinds of pictures became pages. A database can be from before any of them.
const (
	pageOrderMigration = "natural_page_order"
	junkPageMigration  = "mac_junk_pages"
	coverPageMigration = "cover_page_first"
	morePagesMigration = "more_page_kinds"
)

// pageChanges are those changes, the earliest first, each with the way from the
// numbering before it to today's.
var pageChanges = []struct {
	name string
	way  func(names []string) []int
}{
	{pageOrderMigration, archive.PageOrderMap},
	{junkPageMigration, archive.JunkPageMap},
	{coverPageMigration, archive.CoverPageMap},
	{morePagesMigration, archive.MorePagesMap},
}

// MigratePageOrder moves stored page numbers (progress, bookmarks, chapters,
// page flags) to each page's index now, once per database. It opens only comics
// with stored page numbers and reads entry names only. Comics whose
// file is gone are skipped; if the library is unavailable, or a comic can't be
// read or written, it stays unfinished and the next start retries it
// with the first start's cutover (finished comics carry their own marker and
// are not redone).
func (s *Server) MigratePageOrder() {
	last := pageChanges[len(pageChanges)-1].name
	if done, err := s.Store.MigrationDone(last); err != nil || done {
		if err != nil {
			log.Printf("page order: %v", err)
		}
		return
	}
	first, err := s.Store.MigrationDone(last + ":start")
	if err != nil {
		log.Printf("page order: %v", err)
		return
	}
	if first = !first; first {
		// They are kept by page number, also for comics without a stored page.
		if err := os.RemoveAll(pageThumbsRoot(s.CoverDir)); err != nil {
			log.Printf("page order: old page pictures: %v", err)
		}
	}
	// Pages are served in the new numbering from this start on, whether or not
	// the pass can finish today.
	var pending []int // in pageChanges
	starts := make([]time.Time, len(pageChanges))
	for i, c := range pageChanges {
		if starts[i], err = s.Store.MigrationStart(c.name); err != nil {
			log.Printf("page order: %v", err)
			return
		}
		if done, err := s.Store.MigrationDone(c.name); err != nil {
			log.Printf("page order: %v", err)
			return
		} else if !done {
			pending = append(pending, i)
		}
	}
	ids, err := s.Store.PageDataComicIDs()
	if err != nil {
		log.Printf("page order: %v", err)
		return
	}
	if len(ids) > 0 {
		for _, root := range s.comicDirs() {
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
	remapped, skipped, failed := 0, 0, 0
	for _, id := range ids {
		if done, err := s.Store.MigrationDone(last + ":" + id); err == nil && done {
			continue
		}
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
		var moves []store.PageMove
		var keys []string
		any := false
		for _, i := range pending {
			key := pageChanges[i].name + ":" + id
			if done, err := s.Store.MigrationDone(key); err == nil && done {
				continue // by a pass that didn't get to its end
			}
			m := pageChanges[i].way(names)
			any = any || m != nil
			moves = append(moves, store.PageMove{Before: starts[i], Map: m})
			keys = append(keys, key)
		}
		if !any {
			continue
		}
		if err := s.Store.MovePages(id, moves, keys...); err != nil {
			log.Printf("page order: %s: %v (will retry next start)", path, err)
			failed++
			continue
		}
		remapped++
	}
	log.Printf("page order: remapped %d comics (%d gone, %d failed)", remapped, skipped, failed)
	if failed > 0 {
		return
	}
	for _, i := range pending {
		if err := s.Store.MarkMigrationDone(pageChanges[i].name); err != nil {
			log.Printf("page order: %v", err)
		}
	}
}

// ownPages moves the pages that a comic's own details name, its bookmarks and
// its front cover, to where LCS has those pages: the program that wrote them went
// by the name for a page named cover, too.
func ownPages(path string, info *metadata.ComicInfo) {
	if info == nil || len(info.Chapters) == 0 && info.FrontCover == 0 {
		return
	}
	m, err := archive.OldPageMap(path)
	if err != nil {
		log.Printf("pages named in the details of %s: %v", path, err)
	}
	for i, ch := range info.Chapters {
		if ch.Page < len(m) {
			info.Chapters[i].Page = m[ch.Page]
		}
	}
	if info.FrontCover < len(m) {
		info.FrontCover = m[info.FrontCover]
	}
}

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// A page named cover went to the front. Reading places, bookmarks and the rest
// stay on their pages, whatever version they were written with.
func TestReadingPlacesStayWhenTheCoverMoves(t *testing.T) {
	entries := []string{"p1.jpg", "p10.jpg", "p2.jpg", "p3 cover.jpg", "z cover.jpg", "001.jpg", "cover.jpg", "__MACOSX/._1.jpg"}
	// Now: cover, 001, p1, p2, p3 cover, p10, z cover.
	const hour = 3600
	now := time.Now().Unix()
	for name, c := range map[string]struct {
		starts, done []string // migrations of an earlier version
		page         int      // of p2.jpg then
		total        int
		written      int64
	}{
		"byte order":          {nil, nil, 5, 8, now - 10*hour}, // 001 __MACOSX cover p1 p10 p2
		"natural, with junk":  {nil, []string{pageOrderMigration}, 4, 8, now - 10*hour},
		"last version":        {nil, []string{pageOrderMigration, junkPageMigration}, 3, 7, now - 10*hour}, // 001 cover p1 p2
		"never finished, old": {[]string{pageOrderMigration, junkPageMigration}, nil, 5, 8, now - 10*hour},
		"never finished, new": {[]string{pageOrderMigration, junkPageMigration}, nil, 3, 7, now - hour},
	} {
		srv := newTestServer(t)
		srv.CoverDir = t.TempDir()
		writeTestZip(t, filepath.Join(srv.ComicDirs[0], "S/a.cbz"), entries...)
		id := pathToID("S/a.cbz")
		srv.Store.UpsertProgress(store.Progress{ComicID: id, CurrentPage: c.page, TotalPages: c.total})
		db := srv.Store.DB()
		db.Exec(`UPDATE reading_progress SET updated_at = datetime(?, 'unixepoch')`, c.written)
		db.Exec(`INSERT INTO bookmarks (comic_id, page_num, note, created_at) VALUES (?, ?, 'here', datetime(?, 'unixepoch'))`, id, c.page, c.written)
		db.Exec(`INSERT INTO page_flags (comic_id, page, reason, flagged_at) VALUES (?, ?, 'order', ?)`, id, c.page, c.written)
		for _, m := range c.starts {
			db.Exec(`INSERT INTO migrations (name, done_at) VALUES (?, ?)`, m+":start", now-5*hour)
		}
		for _, m := range c.done {
			srv.Store.MarkMigrationDone(m)
		}
		old := srv.pageThumbDir(pathToID("other.cbz"))
		os.MkdirAll(old, 0o755)

		for range 2 {
			srv.MigratePageOrder()
			p, _ := srv.Store.GetProgress(id)
			var mark, flag int
			db.QueryRow(`SELECT page_num FROM bookmarks`).Scan(&mark)
			db.QueryRow(`SELECT page FROM page_flags`).Scan(&flag)
			if p.CurrentPage != 3 || p.TotalPages != 7 || mark != 3 || flag != 3 {
				t.Errorf("%s: at %d of %d, bookmark %d, flag %d; want 3 of 7", name, p.CurrentPage, p.TotalPages, mark, flag)
			}
			db.Exec(`UPDATE reading_progress SET updated_at = datetime(?, 'unixepoch')`, c.written)
		}
		if _, err := os.Stat(old); err == nil {
			t.Errorf("%s: page pictures of the old order kept", name)
		}
	}
}

// The program that wrote a comic's bookmarks counted its pages by name.
func TestOwnBookmarksFollowTheCover(t *testing.T) {
	srv := newTestServer(t)
	p := filepath.Join(srv.ComicDirs[0], "S/a.cbz")
	writeInfoZip(t, p, `<ComicInfo><Pages><Page Image="1" Bookmark="Two"/><Page Image="2" Bookmark="Cover"/></Pages></ComicInfo>`,
		"001.jpg", "002.jpg", "cover.jpg")
	rec := get(srv.NewRouter(), "/comics/"+pathToID("S/a.cbz")+"/info")
	var got struct {
		Chapters []struct {
			Page  int
			Title string
		}
	}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if len(got.Chapters) != 2 || got.Chapters[0].Page != 2 || got.Chapters[1].Page != 0 {
		t.Errorf("chapters %+v", got.Chapters)
	}
}

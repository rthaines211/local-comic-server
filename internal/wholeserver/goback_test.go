package wholeserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestGoingBack practises the steps of docs/GOING-BACK.md: from this version to
// an older one, whose program is OLD_SERVER and whose library of testdata/updates
// is OLD_VERSION. All the older one said before the update it says again, and a
// place read since is kept.
func TestGoingBack(t *testing.T) {
	older, version := os.Getenv("OLD_SERVER"), os.Getenv("OLD_VERSION")
	if older == "" || version == "" {
		t.Skip("set OLD_SERVER and OLD_VERSION to practise going back to an older server")
	}
	newer, err := build()
	if err != nil {
		t.Fatal(err)
	}
	a, b, data, _ := unpack(t, version, t.TempDir())
	library, more := filepath.Join(data, "gutter.db"), map[string]any{"localcv_db_path": filepath.Join(data, "localcv.db")}
	look := func(s *server) (answers map[string]any, pages map[string]string, rows map[string]map[string]map[string]string) {
		db := openRead(t, library)
		defer db.Close() // or nothing can be restored
		rows = map[string]map[string]map[string]string{}
		for _, tb := range tables(t, db) {
			rows[tb.name] = rowsOf(t, db, tb)
		}
		return s.answers(t), s.knownPages(t, db), rows
	}

	s := run(t, older, data, more, a, b)
	s.scan(t, time.Minute)
	said, pages, rows := look(s)
	s.stop(t)

	s = run(t, newer, data, more, a, b)
	s.scan(t, time.Minute)
	var read issue
	for _, i := range s.library(t) {
		if i.Name == "Saga 003 (2012).cbz" {
			read = i
		}
	}
	s.must(t, "PUT", "/reading/"+read.ID, map[string]any{"current_page": 4, "total_pages": 6, "read_at": time.Now().UnixMilli()})
	s.stop(t)

	copies, _ := filepath.Glob(filepath.Join(data, "db-backups", "gutter-before-update-*.db"))
	if len(copies) == 0 {
		t.Fatal("the update left no copy")
	}
	newest := copies[len(copies)-1]
	cmd := exec.Command(newer, "-config", filepath.Join(data, "config.yaml"), "-restore", newest)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("restoring: %v\n%s", err, out)
	}
	t.Logf("%s", out)

	s = run(t, older, data, more, a, b)
	s.scan(t, time.Minute)
	saidNow, pagesNow, rowsNow := look(s)
	leaveOutStatus(said, read.ID) // it was unread
	for path, answer := range said {
		same(t, path, flat(answer), flat(saidNow[path]))
	}
	for what, picture := range pages {
		if !strings.HasPrefix(what, read.ID) && pagesNow[what] != picture {
			t.Errorf("%s is on picture %q, was on %q", what, pagesNow[what], picture)
		}
	}
	if pagesNow[read.ID+" place"] == "" {
		t.Error("the place read since the update is gone")
	}
	for table, was := range rows {
		now := rowsNow[table]
		for key, row := range was {
			if now[key] == nil && table != "last_build" {
				t.Errorf("%s lost %q: %v", table, key, row)
			}
		}
		if len(now) != len(was) && table != "last_build" {
			t.Logf("%s: %d rows, were %d", table, len(now), len(was))
		}
	}
	s.stop(t)

	// And the update again, later.
	s = run(t, newer, data, more, a, b)
	s.scan(t, time.Minute)
	saidNow, pagesNow, _ = look(s)
	for path, answer := range said {
		same(t, "updated again: "+path, flat(answer), flat(saidNow[path]))
	}
	for what, picture := range pages {
		if !strings.HasPrefix(what, read.ID) && pagesNow[what] != picture {
			t.Errorf("updated again: %s is on picture %q, was on %q", what, pagesNow[what], picture)
		}
	}
}

// leaveOutStatus takes the status of one comic out of answers.
func leaveOutStatus(answer any, id string) {
	switch a := answer.(type) {
	case map[string]any:
		if a["id"] == id {
			delete(a, "status")
		}
		for _, v := range a {
			leaveOutStatus(v, id)
		}
	case []any:
		for _, v := range a {
			leaveOutStatus(v, id)
		}
	}
}

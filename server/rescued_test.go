package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// comicOf is a CBZ with these pages, each of its own contents.
func comicOf(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, n := range names {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(strings.Repeat("contents of "+n+" ", 100)))
	}
	zw.Close()
	return b.Bytes()
}

func putFile(t *testing.T, path string, data []byte, at time.Time) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

type infoAnswer struct {
	PageCount  int   `json:"page_count"`
	Incomplete bool  `json:"incomplete"`
	Damaged    []int `json:"damaged_pages"`
	Error      string
	Code       string
}

func infoOf(t *testing.T, srv *Server, id string) (a infoAnswer) {
	t.Helper()
	w := get(srv.NewRouter(), "/comics/"+id+"/info")
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != 200 {
		t.Fatalf("info: %d %s", w.Code, w.Body)
	}
	return a
}

func placeOf(t *testing.T, st *store.Store, id string) string {
	t.Helper()
	p, err := st.GetProgress(id)
	if err != nil || p == nil {
		t.Fatalf("progress of %s: %v, %v", id, p, err)
	}
	return fmt.Sprintf("%d/%d", p.CurrentPage, p.TotalPages)
}

func pagesNamed(from, to int) (names []string) {
	for i := from; i <= to; i++ {
		names = append(names, fmt.Sprintf("p%02d.jpg", i))
	}
	return names
}

func TestIncompleteComicIsMarkedAndItsPlaceKept(t *testing.T) {
	// The first pages come last in the file, so the cut takes page 1 and 2.
	order := append(pagesNamed(3, 10), "p01.jpg", "p02.jpg")
	for how, reopen := range map[string]bool{"scanned": false, "opened before the scan": true} {
		srv, root := newTestServer(t), t.TempDir()
		srv.ComicDirs = []string{root}
		whole := comicOf(t, order...)
		cut := whole[:bytes.Index(whole, []byte("p01.jpg"))+50]
		at := time.Now().Add(-time.Hour)
		ids := map[string]string{}
		for _, n := range []string{"reading", "finished", "marked", "other"} {
			rel := "S/S " + map[string]string{"reading": "001", "finished": "002", "marked": "003", "other": "004"}[n] + ".cbz"
			putFile(t, filepath.Join(root, rel), cut, at)
			ids[n] = pathToID(rel)
		}
		mustScan(t, srv, root)
		if got := infoOf(t, srv, ids["reading"]); !got.Incomplete || got.PageCount != 8 || got.Code != "" || got.Error != "" {
			t.Fatalf("%s: %+v", how, got)
		}
		s := scanStatus(t, srv)
		if len(s.UnreadableComics) != 4 || s.UnreadableComics[0].Code != archive.Incomplete || s.UnreadableComics[0].Text != problemTexts[archive.Incomplete] {
			t.Fatalf("%s: %+v", how, s.UnreadableComics)
		}
		for n, p := range map[string][2]int{"reading": {4, 8}, "finished": {8, 8}, "marked": {1, 1}, "other": {5, 20}} {
			if err := srv.Store.UpsertProgress(store.Progress{ComicID: ids[n], CurrentPage: p[0], TotalPages: p[1]}); err != nil {
				t.Fatal(err)
			}
		}
		mustExec(t, srv.Store, `INSERT INTO bookmarks (comic_id, page_num, note) VALUES ('`+ids["reading"]+`', 0, 'n'), ('`+ids["reading"]+`', 7, 'm')`)

		for i := range 4 {
			putFile(t, filepath.Join(root, fmt.Sprintf("S/S %03d.cbz", i+1)), whole, at.Add(time.Minute))
		}
		if reopen {
			for _, id := range ids {
				if got := infoOf(t, srv, id); got.Incomplete || got.PageCount != 10 {
					t.Errorf("%s: %+v", how, got)
				}
			}
		} else {
			mustScan(t, srv, root)
		}
		check := func() {
			t.Helper()
			for n, want := range map[string]string{
				"reading":  "6/10", // the same page, now two further on
				"finished": "0/10", // the first page that wasn't there
				"marked":   "1/1", "other": "5/20",
			} {
				if got := placeOf(t, srv.Store, ids[n]); got != want {
					t.Errorf("%s, %s: %s, want %s", how, n, got, want)
				}
			}
			var marks []int
			list, err := srv.Store.ListBookmarks(ids["reading"])
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range list {
				marks = append(marks, b.PageNum)
			}
			if fmt.Sprint(marks) != "[2 9]" {
				t.Errorf("%s: bookmarks %v", how, marks)
			}
		}
		check()
		mustScan(t, srv, root) // moves nothing twice
		infoOf(t, srv, ids["reading"])
		check()
		if s := scanStatus(t, srv); s.UnreadableComicCount != 0 {
			t.Errorf("%s: still listed: %+v", how, s.UnreadableComics)
		}
	}
}

// A better copy that is cut off too, and then the whole one.
func TestIncompleteComicGrows(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	srv.ComicDirs = []string{root}
	whole := comicOf(t, pagesNamed(1, 10)...)
	upTo := func(page string) []byte { return whole[:bytes.Index(whole, []byte(page))+50] }
	path, id := filepath.Join(root, "S/S 001.cbz"), pathToID("S/S 001.cbz")
	at := time.Now().Add(-time.Hour)
	step := func(data []byte, want string) {
		t.Helper()
		at = at.Add(time.Minute)
		putFile(t, path, data, at)
		mustScan(t, srv, root)
		if got := placeOf(t, srv.Store, id); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
	putFile(t, path, upTo("p06.jpg"), at)
	mustScan(t, srv, root)
	srv.Store.UpsertProgress(store.Progress{ComicID: id, CurrentPage: 5, TotalPages: 5})
	step(upTo("p09.jpg"), "5/8")
	step(upTo("p03.jpg"), "5/8") // the next copy coming in
	step(whole, "5/10")
	step(whole, "5/10")
	step(upTo("p06.jpg"), "5/10") // a worse copy takes nothing away
	step(whole, "5/10")
}

func TestDamagedPageOfACBRIsTold(t *testing.T) {
	srv, root := newTestServer(t), t.TempDir()
	srv.ComicDirs = []string{root}
	path := filepath.Join(root, "S", "S 001.cbr")
	copyFixture(t, "rar5.cbr", path)
	b, _ := os.ReadFile(path)
	for i := range 20 {
		b[3000+i] ^= 0xff
	}
	os.WriteFile(path, b, 0o644)
	mustScan(t, srv, root)
	got := infoOf(t, srv, pathToID("S/S 001.cbr"))
	if got.PageCount != 4 || got.Incomplete || len(got.Damaged) != 1 || got.Code != "" {
		t.Fatalf("%+v", got)
	}
	for p := range 4 {
		status, code, _ := problemOf(t, srv, "S/S 001.cbr", fmt.Sprintf("/pages/%d", p))
		// A page that came out in full with a flaw is still shown.
		if ok := status == 200 || p == got.Damaged[0] && status == 404 && code == damagedPage; !ok {
			t.Errorf("page %d: %d %q", p, status, code)
		}
	}
}

func settleFast(t *testing.T) {
	fresh, watch := freshFor, settleFor
	SetSettling(2*time.Minute, 60*time.Millisecond)
	t.Cleanup(func() { SetSettling(fresh, watch) })
}

func TestGrowingFileIsLeftForTheNextScan(t *testing.T) {
	settleFast(t)
	srv, root := newTestServer(t), t.TempDir()
	srv.ComicDirs = []string{root}
	hour := time.Now().Add(-time.Hour)
	whole := comicOf(t, pagesNamed(1, 10)...)
	putFile(t, filepath.Join(root, "Old/Old 001.cbz"), whole, hour)
	mustScan(t, srv, root)
	id := pathToID("Old/Old 001.cbz")
	was := srv.Store.IssueStamp(id)

	// grow writes to a file until stop.
	grow := func(rel string) (stop func()) {
		path := filepath.Join(root, rel)
		putFile(t, path, whole[:2000], time.Now())
		var done atomic.Bool
		ended := make(chan bool)
		go func() {
			defer close(ended)
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				return
			}
			defer f.Close()
			for !done.Load() {
				f.Write([]byte("more"))
				time.Sleep(5 * time.Millisecond)
			}
		}()
		return func() { done.Store(true); <-ended }
	}
	stops := []func(){grow("New/New 001.cbz"), grow("Old/Old 001.cbz"), grow("Old/Old 002.cbz"), grow("Loose 001.cbz")}
	putFile(t, filepath.Join(root, "Old/Old 003.cbz"), comicOf(t, "x.jpg"), time.Now())  // copied already
	putFile(t, filepath.Join(root, "New/New 002.cbz"), whole[:len(whole)/2], time.Now()) // a download that pauses
	putFile(t, filepath.Join(root, "Cut/Cut 001.cbz"), whole[:len(whole)/2], hour)       // one that stopped long ago
	s := mustScan(t, srv, root)
	for _, stop := range stops {
		stop()
	}
	if got := fmt.Sprint(library(t, srv.Store)); got != "[cut: Cut 001.cbz old: Old 001.cbz, Old 003.cbz]" {
		t.Errorf("listed: %s", got)
	}
	if s.StillCopying != 5 {
		t.Errorf("still copying: %d", s.StillCopying)
	}
	if now := srv.Store.IssueStamp(id); now != was {
		t.Errorf("the changing comic is noted as %v, was %v", now, was)
	}
	if u := scanStatus(t, srv).UnreadableComics; len(u) != 1 || u[0].Code != archive.Incomplete || filepath.Base(u[0].Path) != "Cut 001.cbz" {
		t.Errorf("unreadable: %+v", u)
	}

	// They are complete.
	for _, rel := range []string{"New/New 001.cbz", "Old/Old 001.cbz", "Old/Old 002.cbz", "Loose 001.cbz", "New/New 002.cbz"} {
		putFile(t, filepath.Join(root, rel), whole, time.Now())
	}
	s = mustScan(t, srv, root)
	if got := fmt.Sprint(library(t, srv.Store)); s.StillCopying != 0 ||
		got != "[cut: Cut 001.cbz loose: Loose 001.cbz new: New 001.cbz, New 002.cbz old: Old 001.cbz, Old 002.cbz, Old 003.cbz]" {
		t.Errorf("%d copying, listed: %s", s.StillCopying, got)
	}
	if u := scanStatus(t, srv).UnreadableComicCount; u != 1 {
		t.Errorf("%d unreadable", u)
	}
}

// A comic renamed right after it was added is the same one, however new it is.
func TestFreshFileUnderAnotherNameIsFollowed(t *testing.T) {
	settleFast(t)
	srv, root := newTestServer(t), t.TempDir()
	srv.ComicDirs = []string{root}
	whole := comicOf(t, pagesNamed(1, 10)...)
	at := time.Now().Add(-90 * time.Second)
	old := filepath.Join(root, "S/S 001.cbz")
	putFile(t, old, whole, at)
	putFile(t, filepath.Join(root, "S/S 002.cbz"), comicOf(t, "x.jpg"), at)
	mustScan(t, srv, root)
	srv.Store.UpsertProgress(store.Progress{ComicID: pathToID("S/S 001.cbz"), CurrentPage: 3, TotalPages: 10})
	os.Rename(old, filepath.Join(root, "S/S 001 (2012).cbz"))
	mustScan(t, srv, root)
	if got := placeOf(t, srv.Store, pathToID("S/S 001 (2012).cbz")); got != "3/10" {
		t.Error(got)
	}
}

func TestFollowUp(t *testing.T) {
	scans := make(chan bool, 10)
	f := NewFollowUp(func() { scans <- true })
	f.first = 5 * time.Millisecond
	for i, want := range []time.Duration{1, 2, 4, 8, 16, 16} {
		f.After(3)
		if f.wait != want*f.first {
			t.Errorf("after scan %d: %v", i, f.wait)
		}
		select {
		case <-scans:
		case <-time.After(5 * time.Second):
			t.Fatal("no scan")
		}
	}
	f.After(1)
	f.After(0)
	select {
	case <-scans:
		t.Error("a scan with nothing left")
	case <-time.After(150 * time.Millisecond):
	}
	if f.After(1); f.wait != f.first {
		t.Errorf("starts again with %v", f.wait)
	}
	<-scans
}

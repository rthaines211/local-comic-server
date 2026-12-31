package store

import (
	"reflect"
	"sort"
	"testing"
	"time"
)

var later = time.Now().Add(time.Hour) // rows written by the test count as older than the pass

func progressPage(t *testing.T, s *Store, id string) int {
	t.Helper()
	p, err := s.GetProgress(id)
	if err != nil || p == nil {
		t.Fatalf("GetProgress(%s): %v %v", id, p, err)
	}
	return p.CurrentPage
}

func TestRemapPagesProgress(t *testing.T) {
	s := newTestStore(t)
	s.UpsertProgress(Progress{ComicID: "c1", CurrentPage: 1, TotalPages: 3})
	if err := s.RemapPages("c1", []int{0, 2, 1}, later, "t:c1"); err != nil {
		t.Fatal(err)
	}
	if got := progressPage(t, s, "c1"); got != 2 {
		t.Fatalf("current_page = %d, want 2", got)
	}
}

func TestRemapPagesLastPageKept(t *testing.T) {
	s := newTestStore(t)
	s.UpsertProgress(Progress{ComicID: "c1", CurrentPage: 2, TotalPages: 3})
	s.UpsertProgress(Progress{ComicID: "c2", CurrentPage: 3, TotalPages: 3})
	for _, id := range []string{"c1", "c2"} {
		if err := s.RemapPages(id, []int{2, 1, 0}, later, "t:"+id); err != nil {
			t.Fatal(err)
		}
	}
	if got := progressPage(t, s, "c1"); got != 2 {
		t.Fatalf("last page moved to %d, want 2 (finished stays finished)", got)
	}
	if got := progressPage(t, s, "c2"); got != 3 {
		t.Fatalf("past-end progress moved to %d, want 3", got)
	}
}

func TestRemapPagesSkipsNewerProgress(t *testing.T) {
	s := newTestStore(t)
	s.UpsertProgress(Progress{ComicID: "c1", CurrentPage: 1, TotalPages: 3})
	if err := s.RemapPages("c1", []int{0, 2, 1}, time.Now().Add(-time.Hour), "t:c1"); err != nil {
		t.Fatal(err)
	}
	if got := progressPage(t, s, "c1"); got != 1 {
		t.Fatalf("progress written after the pass started was remapped to %d", got)
	}
}

func pagesOf(t *testing.T, s *Store, q, id string) map[int]string {
	t.Helper()
	rows, err := s.db.Query(q, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int]string{}
	for rows.Next() {
		var p int
		var v string
		rows.Scan(&p, &v)
		out[p] = v
	}
	return out
}

func TestRemapPagesUniqueSwap(t *testing.T) {
	s := newTestStore(t)
	for i, title := range []string{"A", "B", "C"} {
		if err := s.AddChapter(Chapter{ComicID: "c1", PageNum: i, Title: title}); err != nil {
			t.Fatal(err)
		}
		if err := s.FlagPage("c1", i, title, ""); err != nil {
			t.Fatal(err)
		}
	}
	s.db.Exec(`INSERT INTO bookmarks (comic_id, page_num, note) VALUES ('c1', 0, 'A'), ('c1', 1, 'B')`)

	if err := s.RemapPages("c1", []int{1, 2, 0}, later, "t:c1"); err != nil {
		t.Fatal(err)
	}
	want := map[int]string{1: "A", 2: "B", 0: "C"}
	if got := pagesOf(t, s, `SELECT page_num, title FROM chapters WHERE comic_id=?`, "c1"); !reflect.DeepEqual(got, want) {
		t.Errorf("chapters = %v, want %v", got, want)
	}
	if got := pagesOf(t, s, `SELECT page, reason FROM page_flags WHERE comic_id=?`, "c1"); !reflect.DeepEqual(got, want) {
		t.Errorf("page_flags = %v, want %v", got, want)
	}
	if got := pagesOf(t, s, `SELECT page_num, note FROM bookmarks WHERE comic_id=?`, "c1"); !reflect.DeepEqual(got, map[int]string{1: "A", 2: "B"}) {
		t.Errorf("bookmarks = %v", got)
	}
}

func TestRemapPagesOutOfRangeKept(t *testing.T) {
	s := newTestStore(t)
	s.AddChapter(Chapter{ComicID: "c1", PageNum: 7, Title: "X"})
	if err := s.RemapPages("c1", []int{2, 1, 0}, later, "t:c1"); err != nil {
		t.Fatal(err)
	}
	if got := pagesOf(t, s, `SELECT page_num, title FROM chapters WHERE comic_id=?`, "c1"); !reflect.DeepEqual(got, map[int]string{7: "X"}) {
		t.Fatalf("chapters = %v, want page 7 kept", got)
	}
}

func TestPageDataComicIDs(t *testing.T) {
	s := newTestStore(t)
	s.UpsertProgress(Progress{ComicID: "p", CurrentPage: 1, TotalPages: 3})
	s.AddChapter(Chapter{ComicID: "c", PageNum: 1, Title: "X"})
	s.FlagPage("f", 1, "", "")
	s.db.Exec(`INSERT INTO bookmarks (comic_id, page_num) VALUES ('b', 1), ('p', 2)`)
	got, err := s.PageDataComicIDs()
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if want := []string{"b", "c", "f", "p"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("PageDataComicIDs = %v, want %v", got, want)
	}
}

func TestMigrationFlag(t *testing.T) {
	s := newTestStore(t)
	if done, err := s.MigrationDone("x"); err != nil || done {
		t.Fatalf("fresh flag: done=%v err=%v", done, err)
	}
	if err := s.MarkMigrationDone("x"); err != nil {
		t.Fatal(err)
	}
	if done, _ := s.MigrationDone("x"); !done {
		t.Fatal("flag not set")
	}
}

// Rows written after the cutover are already in the new order.
func TestRemapPagesSkipsNewerRows(t *testing.T) {
	s := newTestStore(t)
	s.AddChapter(Chapter{ComicID: "c1", PageNum: 0, Title: "A"})
	s.AddBookmark(Bookmark{ComicID: "c1", PageNum: 0, Note: "A"})
	s.FlagPage("c1", 0, "A", "")
	if err := s.RemapPages("c1", []int{1, 0}, time.Now().Add(-time.Hour), "t:c1"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT page_num, title FROM chapters WHERE comic_id=?`,
		`SELECT page_num, note FROM bookmarks WHERE comic_id=?`,
		`SELECT page, reason FROM page_flags WHERE comic_id=?`,
	} {
		if got := pagesOf(t, s, q, "c1"); !reflect.DeepEqual(got, map[int]string{0: "A"}) {
			t.Errorf("%s: %v, want page 0 kept", q, got)
		}
	}
}

func TestRemapProgressPagesGone(t *testing.T) {
	first := []int{-1, -1, 0, 1} // two files that weren't pages, then two pages
	last := []int{0, 1, -2, -2}
	for _, c := range []struct {
		m                []int
		cur, total       int
		wantCur, wantTot int
	}{
		{first, 2, 4, 0, 2},
		{first, 0, 4, 0, 2},
		{first, 3, 4, 1, 2}, // on the last page
		{first, 4, 4, 2, 2}, // past it
		{last, 0, 4, 0, 2},
		{last, 1, 4, 1, 2}, // had read every real page
		{last, 2, 4, 1, 2},
		{last, 1, 2, 1, 2}, // the count came from the comic's details
		{last, 2, 2, 2, 2},
		{[]int{0, 2, 4}, 1, 3, 2, 5}, // pages came in between
		{[]int{0, 2, 4}, 2, 3, 2, 3}, // finished stays finished
		{[]int{-1, 0, 3}, 1, 3, 0, 4},
	} {
		if cur, tot := remapProgress(c.m, c.cur, c.total); cur != c.wantCur || tot != c.wantTot {
			t.Errorf("remapProgress(%v, %d, %d) = %d, %d, want %d, %d", c.m, c.cur, c.total, cur, tot, c.wantCur, c.wantTot)
		}
	}
}

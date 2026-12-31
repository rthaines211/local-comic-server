package store

import (
	"testing"
	"time"
)

func TestReadingCountsOnItsOwnDay(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	was := time.Local
	time.Local = ny
	defer func() { time.Local = was }()

	s := newTestStore(t)
	// 9:30 PM each evening over the end of summer time, and one just past midnight.
	for i := range 6 {
		began := time.Date(2026, 10, 29+i, 21, 30, 0, 0, ny)
		if _, err := s.CreateSession(ReadingSession{ComicID: "c", StartedAt: began, EndedAt: began, PagesRead: 10 + i, DurationS: 60}); err != nil {
			t.Fatal(err)
		}
	}
	began := time.Date(2026, 10, 30, 0, 5, 0, 0, ny)
	s.CreateSession(ReadingSession{ComicID: "c", StartedAt: began, EndedAt: began, PagesRead: 100, DurationS: 60})

	days, err := s.pagesPerDay(7, time.Date(2026, 11, 3, 23, 0, 0, 0, ny))
	if err != nil {
		t.Fatal(err)
	}
	want := []DailyPages{{"2026-10-28", 0}, {"2026-10-29", 10}, {"2026-10-30", 111}, {"2026-10-31", 12}, {"2026-11-01", 13}, {"2026-11-02", 14}, {"2026-11-03", 15}}
	for i := range want {
		if days[i] != want[i] {
			t.Errorf("got %+v, want %+v", days[i], want[i])
		}
	}
	if read, _ := s.SessionDays(); len(read) != 6 || read[0].Format(time.DateOnly) != "2026-10-29" {
		t.Errorf("days %v", read)
	}
	hours, _ := s.HourHistogram()
	if hours[21].Pages != 75 || hours[0].Pages != 100 {
		t.Errorf("hours %v", hours)
	}
}

func TestRepairPlaces(t *testing.T) {
	s := newTestStore(t)
	for id, p := range map[string][2]int{"empty": {0, 0}, "chapters": {0, 0}, "minus": {-5, 20}, "three": {3, 0}, "fine": {4, 20}, "read": {20, 20}} {
		if _, err := s.db.Exec(`INSERT INTO reading_progress (comic_id, current_page, total_pages) VALUES (?, ?, ?)`, id, p[0], p[1]); err != nil {
			t.Fatal(err)
		}
	}
	s.AddChapter(Chapter{ComicID: "chapters", PageNum: 8, Title: "Two"})
	if err := repairPlaces(s.db); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][2]int{"chapters": {0, 9}, "minus": {0, 20}, "three": {3, 4}, "fine": {4, 20}, "read": {20, 20}} {
		if p, err := s.GetProgress(id); err != nil || p.CurrentPage != want[0] || p.TotalPages != want[1] {
			t.Errorf("%s: %+v %v", id, p, err)
		}
	}
	if _, err := s.GetProgress("empty"); err != ErrNotFound {
		t.Error("0 of 0 stayed")
	}
}

// Every way a series or comic gets another id goes through these.
func TestListsAreSentAgainAfterARename(t *testing.T) {
	s := newTestStore(t)
	s.UpsertSeries(Series{ID: "old", Name: "Old", FolderPath: "/c/Old", IssueCount: 1})
	s.ReplaceIssues("old", []Issue{{ID: "i1", SeriesID: "old", Filename: "1.cbz"}})
	s.UpsertQueue(Queue{ID: "q", Name: "Next"}, []string{"other", "old"})
	s.UpsertQueue(Queue{ID: "q2", Name: "Not in it"}, []string{"other"})
	if err := s.UpsertUserArc("a", "Arc", []string{"i1"}); err != nil {
		t.Fatal(err)
	}
	age := func() {
		for _, table := range []string{"series", "queues", "story_arcs"} {
			if _, err := s.db.Exec(`UPDATE ` + table + ` SET updated_at = '2026-01-01 00:00:00'`); err != nil {
				t.Fatal(err)
			}
		}
	}
	since := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Unix()
	check := func(what, series string) {
		t.Helper()
		if q, err := s.ListQueuesUpdatedSince(since); err != nil || len(q) != 1 || q[0].ID != "q" {
			t.Errorf("%s: queues %v %v", what, q, err)
		}
		if ids, _ := s.ListQueueSeriesIDs("q"); len(ids) != 2 || ids[1] != series {
			t.Errorf("%s: the list has %v", what, ids)
		}
		if a, err := s.ListArcsUpdatedSince(since); err != nil || len(a) != 1 {
			t.Errorf("%s: arcs %v %v", what, a, err)
		}
		if sr, err := s.ListSeriesUpdatedSince(since); err != nil || len(sr) != 1 {
			t.Errorf("%s: series %v %v", what, sr, err)
		}
	}
	age()
	if err := s.MigrateSeriesFolder("old", "new", "/c/New", "New", []IDPair{{Old: "i1", New: "i2"}}); err != nil {
		t.Fatal(err)
	}
	check("renamed", "new")
	age()
	if err := s.MoveSeries([]SeriesMove{{From: "new", To: "third", Folder: "/c/Third", Name: "Third", Issues: []IDPair{{Old: "i2", New: "i3"}}}}); err != nil {
		t.Fatal(err)
	}
	check("found in another folder", "third")
}

package store

import (
	"slices"
	"testing"
	"time"
)

// A library from before the lists were compared: a device that was here since a
// list last changed has that list, so what it leaves out it took out.
func TestUpdatePutsRightWhatOlderLCSStored(t *testing.T) {
	path := t.TempDir() + "/old.db"
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, q := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO queues (id, name, updated_at) VALUES ('q', 'Next', datetime('now', '-1 day'))`, nil},
		{`INSERT INTO queue_series (queue_id, series_id, position) VALUES ('q', 'a', 0), ('q', 'b', 1)`, nil},
		{`INSERT INTO devices_seen (id, first_seen, last_seen) VALUES ('here', 0, ?), ('away', 0, ?)`, []any{now.UnixMilli(), now.AddDate(0, 0, -3).UnixMilli()}},
		{`INSERT INTO reading_progress (comic_id, current_page, total_pages, read_at) VALUES ('ahead', 3, 9, ?), ('fine', 4, 9, ?)`,
			[]any{now.Add(48 * time.Hour).UnixMilli(), now.Add(-time.Hour).UnixMilli()}},
		{`INSERT INTO reading_sessions (comic_id, series_id, started_at, ended_at, pages_read, duration_s) VALUES
			('c', 's', '2026-01-01T10:00:00Z', '2026-01-01T10:05:00Z', 5, 300), ('c', 's', '2026-01-01T10:00:00Z', '2026-01-01T10:05:00Z', 5, 300),
			('c', 's', '2026-01-01T12:00:00Z', '2026-01-01T12:05:00Z', 5, 300)`, nil},
		{`DELETE FROM list_seen`, nil},
		{`DELETE FROM migrations WHERE name IN ('repair_ahead', 'sessions_once', 'lists_seen')`, nil},
	} {
		if _, err := s.db.Exec(q.q, q.args...); err != nil {
			t.Fatalf("%s: %v", q.q, err)
		}
	}
	s.Close()
	if s, err = NewStore(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, n, _ := s.ListSessions(1, 10); n != 2 {
		t.Errorf("%d sessions", n)
	}
	soon := time.Now().UnixMilli()
	if err := s.UpsertProgress(Progress{ComicID: "ahead", CurrentPage: 5, TotalPages: 9, ReadAt: &soon}); err != nil {
		t.Errorf("a new page after one from the future: %v", err)
	}
	if err := s.SaveQueue(Queue{ID: "q", Name: "Next"}, []string{"b", "c"}, ListFrom{Device: "here"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveQueue(Queue{ID: "q", Name: "Next"}, []string{"a", "d"}, ListFrom{Device: "away"}); err != nil {
		t.Fatal(err)
	}
	// "here" took a out. What "away" had isn't known, so all it has stays.
	if got, _ := s.ListQueueSeriesIDs("q"); !slices.Equal(got, []string{"b", "c", "a", "d"}) {
		t.Errorf("%v", got)
	}
}

func TestMergeList(t *testing.T) {
	list := func(ids ...string) ListState { return ListState{Name: "n", Items: ids} }
	for name, c := range map[string]struct{ base, ours, mine, want ListState }{
		"both add":          {list("a", "b"), list("a", "b", "c"), list("a", "b", "d"), list("a", "b", "c", "d")},
		"both take out":     {list("a", "b", "c"), list("b", "c"), list("a", "b"), list("b")},
		"mine at the top":   {list("a", "b"), list("a", "b", "c"), list("x", "a", "b"), list("x", "a", "b", "c")},
		"mine reordered":    {list("a", "b", "c"), list("a", "b", "c", "d"), list("c", "a", "b"), list("c", "a", "b", "d")},
		"ours reordered":    {list("a", "b", "c"), list("c", "b", "a"), list("a", "b", "c", "x"), list("c", "b", "a", "x")},
		"nothing in common": {list(), list("a"), list("b"), list("a", "b")},
		"mine renamed":      {list("a"), list("a", "b"), ListState{Name: "new", Items: []string{"a"}}, ListState{Name: "new", Items: []string{"a", "b"}}},
	} {
		if got := mergeList(c.base, c.ours, c.mine); !got.same(c.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// Two comics that swap names: each is found under what it was called.
func TestMovedIDsSwap(t *testing.T) {
	s := newTestStore(t)
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range [][2]string{{"a", "moving:1"}, {"b", "a"}, {"moving:1", "b"}, {"b", "c"}} {
		if err := noteMovedTx(tx, movedComic, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	comics, _, err := s.MovedSince(0)
	if err != nil || comics["a"] != "c" || comics["b"] != "c" || len(comics) != 2 {
		t.Errorf("%v %v", comics, err)
	}
}

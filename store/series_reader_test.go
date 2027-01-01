package store

import (
	"path/filepath"
	"testing"
	"time"
)

// Two folders made one series keep what was said about either, and a series
// taken apart gives it to each part.
func TestSeriesReaderJoinedAndSplit(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "gutter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{
		`INSERT INTO series (id, name, folder_path, cover_path, writer, penciller, publisher, year) VALUES ('a', 'A', '/c/A', '', '', '', '', 0), ('b', 'B', '/c/B', '', '', '', '', 0)`,
		`INSERT INTO issues (id, series_id, filename, number) VALUES ('a1', 'a', 'a1.cbz', '1'), ('b1', 'b', 'b1.cbz', '1')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	rtl, four, two := "rtl", 4, 2
	now := time.Now().UnixMilli()
	set := func(id string, d *string, stars *int) {
		t.Helper()
		if _, err := s.SetSeriesReader(id, d, stars, now); err != nil {
			t.Fatal(err)
		}
	}
	set("a", &rtl, &four)
	set("b", nil, &two)
	if err := s.JoinSeries("a", "b", "", "", false); err != nil {
		t.Fatal(err)
	}
	r, err := s.SetSeriesReader("b", nil, nil, now)
	if err != nil || r.Direction != "rtl" || r.Stars != 2 {
		t.Errorf("joined: %+v, %v", r, err)
	}
	if err := s.SplitSeries("b", []SeriesPart{{Series: Series{ID: "c", Name: "C", FolderPath: "/c/C"}, Comics: []string{"a1"}}}); err != nil {
		t.Fatal(err)
	}
	if d, err := s.DirectionFor("a1"); err != nil || d != "rtl" {
		t.Errorf("taken apart: %q, %v", d, err)
	}
	// A clock that is ahead doesn't win for days.
	if r, err = s.SetSeriesReader("c", nil, &four, now+int64(72*time.Hour/time.Millisecond)); err != nil || r.StarsAt > time.Now().UnixMilli() {
		t.Errorf("%+v, %v", r, err)
	}
}

// An annual is shown in its series, and reads in that one's direction.
func TestDirectionOfAnAnnual(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "gutter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{
		`INSERT INTO series (id, name, folder_path) VALUES ('a', 'A', '/c/A'), ('b', 'B Annual', '/c/B')`,
		`INSERT INTO issues (id, series_id, filename, number) VALUES ('b1', 'b', 'b1.cbz', '1')`,
		`INSERT INTO series_annuals (annual_id, parent_id, set_by) VALUES ('b', 'a', 'user')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	rtl, ltr := "rtl", "ltr"
	s.SetSeriesReader("b", &ltr, nil, 1)
	s.SetSeriesReader("a", &rtl, nil, 1)
	if d, err := s.DirectionFor("b1"); err != nil || d != "rtl" {
		t.Errorf("%q, %v", d, err)
	}
}

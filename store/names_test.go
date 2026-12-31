package store

import (
	"path/filepath"
	"testing"
)

func TestSeriesName(t *testing.T) {
	for folder, want := range map[string]string{
		"Saga (2012) (Digital) (Zone Empire)":         "Saga (2012)",
		"Saga_(2012)_(Digital)_(Zone-Empire)":         "Saga (2012)",
		"The_Wicked_+_The_Divine":                     "The Wicked + The Divine",
		"Saga (2012-2018) (001-054) (digital-Empire)": "Saga (2012-2018)",
		"Saga 001-054 (2012)":                         "Saga 001-054 (2012)",
		"Paper Girls (2015) (c2c) (Minutemen-DTs)":    "Paper Girls (2015)",
		"Paper Girls (Digital) (2015)":                "Paper Girls (2015)",
		"Batman (2011) (DCP)":                         "Batman (2011)",
		"Batman (2011) [The Last Kryptonian-DCP]":     "Batman (2011)",
		"Batman (New 52)":                             "Batman (New 52)",
		"Batman (New 52) (2011)":                      "Batman (New 52) (2011)",
		"Batman (2011) (New 52)":                      "Batman (2011) (New 52)",
		"Avengers (Vol. 2)":                           "Avengers (Vol. 2)",
		"Spider-Man (Web of Life)":                    "Spider-Man (Web of Life)",
		"Star Wars (Empire)":                          "Star Wars (Empire)",
		"[2012] Saga":                                 "[2012] Saga",
		"Saga (2012)":                                 "Saga (2012)",
		"Saga":                                        "Saga",
		"(Digital)":                                   "(Digital)",
		"(2012) (Digital)":                            "(2012) (Digital)",
		"Rook_ Exodus (2024)":                         "Rook Exodus (2024)",
		"進撃の巨人 (Digital)":                             "進撃の巨人",
	} {
		got := SeriesName(folder)
		if got != want {
			t.Errorf("SeriesName(%q) = %q, want %q", folder, got, want)
		}
		if again := SeriesName(got); again != got {
			t.Errorf("SeriesName(%q) = %q, not the same", got, again)
		}
	}
}

// A library from before: only what nobody typed gets a better name, year or
// number, and only once.
func TestTidyLibraryLeavesWhatWasTyped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "l.db")
	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		id, name, folder string
		year             int
	}{
		{"a", "Saga (2012) (Digital) (Zone Empire)", "/c/Saga (2012) (Digital) (Zone Empire)", 0},
		{"b", "My_Saga (Digital)", "/c/Saga_2 (2013)", 1999},
		{"c", "Batman (2016)", "/c/Batman (2016)", 0},
		{"d", "Monster", "/c/Monster", 0},
	} {
		mustExec(t, s, `INSERT INTO series (id, name, folder_path, cover_path, writer, penciller, publisher, issue_count, year) VALUES (?, ?, ?, '', '', '', '', 1, ?)`, r.id, r.name, r.folder, r.year)
	}
	for _, r := range [][3]string{{"i1", "Saga v01.cbz", "01"}, {"i2", "Saga v02.cbz", "02"}, {"i3", "Saga 003.cbz", "003"}} {
		mustExec(t, s, `INSERT INTO issues (id, series_id, filename, number, position) VALUES (?, 'a', ?, ?, 0)`, r[0], r[1], r[2])
	}
	mustExec(t, s, `INSERT INTO issue_enrichment (issue_id, comicvine_issue_id, enriched_at, manual_fields) VALUES ('i2', 0, 1, '["number"]')`)
	check := func(id, name string, year int) {
		t.Helper()
		if sr, err := s.GetSeries(id); err != nil || sr.Name != name || sr.Year != year {
			t.Errorf("%s: %+v %v, want %q %d", id, sr, err, name, year)
		}
	}
	again := func() {
		t.Helper()
		s.Close()
		if s, err = NewStore(path); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(t, s, `DELETE FROM migrations WHERE name = 'tidy_names'`)
	again()
	defer func() { s.Close() }()
	check("a", "Saga (2012)", 2012)
	check("b", "My_Saga (Digital)", 1999)
	check("c", "Batman (2016)", 2016)
	check("d", "Monster", 0)
	for id, want := range map[string]string{"i1": "1", "i2": "02", "i3": "003"} {
		var n string
		if err := s.DB().QueryRow(`SELECT number FROM issues WHERE id = ?`, id).Scan(&n); err != nil || n != want {
			t.Errorf("%s = %q %v, want %q", id, n, err, want)
		}
	}
	// What someone sets later stays.
	name, year := "Batman (2016)_x", 0
	if err := s.UpdateSeriesMetadata("c", SeriesMetadataPatch{Name: &name, Year: &year}); err != nil {
		t.Fatal(err)
	}
	again()
	check("c", name, 0)
}

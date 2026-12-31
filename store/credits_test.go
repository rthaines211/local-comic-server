package store

import (
	"encoding/json"
	"slices"
	"testing"
)

func creditsOf(t *testing.T, s *Store, id string) []Creator {
	t.Helper()
	e, err := s.GetSeriesEnrichment(id)
	if err != nil {
		t.Fatal(err)
	}
	var out []Creator
	if err := json.Unmarshal([]byte(e.Creators), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantCredits(t *testing.T, s *Store, what string, want ...Creator) {
	t.Helper()
	if got := creditsOf(t, s, "sin"); !slices.Equal(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

func matchSin(t *testing.T, s *Store, creators string) {
	t.Helper()
	if err := s.UpsertSeriesEnrichment(SeriesEnrichment{SeriesID: "sin", VolumeID: 1, Creators: creators, Status: "confirmed"}); err != nil {
		t.Fatal(err)
	}
}

func typeIn(t *testing.T, s *Store, p SeriesMetadataPatch) {
	t.Helper()
	if err := s.UpdateSeriesMetadata("sin", p); err != nil {
		t.Fatal(err)
	}
}

func TestTypingAWriterLeavesTheOtherCredits(t *testing.T) {
	s := newTestStore(t)
	seedSeries(t, s, "sin", "Sin City")
	matchSin(t, s, `[{"id":1,"name":"Frank Miller","role":"writer, artist, cover"},{"id":2,"name":"Lynn Varley","role":"colorist"},{"id":3,"name":"Bo","role":"cover artist"}]`)

	typeIn(t, s, SeriesMetadataPatch{Writer: strp("Ann Writer, lynn varley")})
	miller, varley, bo := Creator{1, "Frank Miller", "artist, cover"}, Creator{2, "Lynn Varley", "colorist"}, Creator{3, "Bo", "cover artist"}
	ann, lynn := Creator{0, "Ann Writer", "writer"}, Creator{2, "lynn varley", "writer"}
	wantCredits(t, s, "a typed writer", miller, varley, bo, ann, lynn)

	// The match is made again: only the writer was typed.
	matchSin(t, s, `[{"id":9,"name":"New Pen","role":"writer, penciler"},{"id":8,"name":"Ann Writer","role":"editor"}]`)
	wantCredits(t, s, "after another match", Creator{9, "New Pen", "penciler"}, Creator{8, "Ann Writer", "editor"}, Creator{8, "Ann Writer", "writer"}, lynn)

	typeIn(t, s, SeriesMetadataPatch{Penciller: strp("Me")})
	matchSin(t, s, `[{"id":1,"name":"Frank Miller","role":"writer, artist, cover"}]`)
	wantCredits(t, s, "both typed", Creator{1, "Frank Miller", "cover"}, Creator{8, "Ann Writer", "writer"}, lynn, Creator{0, "Me", "penciller"})

	if err := s.ClearMatchDetails("sin"); err != nil {
		t.Fatal(err)
	}
	wantCredits(t, s, "no match", Creator{8, "Ann Writer", "writer"}, lynn, Creator{0, "Me", "penciller"})
}

func TestCreditTypedAsNothingStays(t *testing.T) {
	s := newTestStore(t)
	seedSeries(t, s, "sin", "Sin City")
	typeIn(t, s, SeriesMetadataPatch{Writer: strp("")})
	matchSin(t, s, `[{"id":1,"name":"Frank Miller","role":"writer, artist"}]`)
	wantCredits(t, s, "a match", Creator{1, "Frank Miller", "artist"})
	was, err := s.GetSeries("sin")
	if err != nil {
		t.Fatal(err)
	}
	was.Writer, was.Penciller, was.IssueCount = "The File's", "The File's", was.IssueCount+1
	if err := s.UpsertSeries(*was); err != nil {
		t.Fatal(err)
	}
	if now, _ := s.GetSeries("sin"); now.Writer != "" || now.Penciller != "The File's" {
		t.Errorf("a scan made the writer %q, the penciller %q", now.Writer, now.Penciller)
	}
}

// Before the jobs were noted apart, "creators" was both.
func TestOldTypedCreditsStayWhole(t *testing.T) {
	s := newTestStore(t)
	seedSeries(t, s, "sin", "Sin City")
	matchSin(t, s, `[{"name":"Mine","role":"writer"},{"name":"Col","role":"colorist"}]`)
	if _, err := s.db.Exec(`UPDATE series_enrichment SET manual_fields = '["creators"]'`); err != nil {
		t.Fatal(err)
	}
	matchSin(t, s, `[{"id":1,"name":"Frank Miller","role":"writer, artist"}]`)
	wantCredits(t, s, "a match", Creator{0, "Mine", "writer"}, Creator{0, "Col", "colorist"})
}

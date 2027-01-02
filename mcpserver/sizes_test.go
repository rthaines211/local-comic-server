package mcpserver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/server"
	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// largeLibrary has some 5,000 comics in 241 series, one of 1,000 issues, with ids,
// names and texts as long as real ones are.
func largeLibrary(t *testing.T) *fake {
	var s shelf
	words := strings.Repeat("A detective follows a trail of paper flowers through a flooded city. ", 12)
	fill := func(id, name string, n int) {
		v := s.add(id, name, n)
		v.Year, v.Publisher, v.Writer = 1999, "Dark Lantern Comics", "Alexandra Featherstone, Bartholomew Quill"
		v.Genres, v.Description = []string{"Science Fiction", "Mystery", "Adventure"}, strings.Repeat(words, 3)
		for i := range v.Issues {
			iss := &v.Issues[i]
			iss.Title, iss.Summary, iss.CoverDate, iss.PageCount = "The Lighthouse at the End of the World", words, "1999-10-01", 28
			iss.Name = fmt.Sprintf("%s %03d (1999) (Digital) (Lantern-Scans).cbz", name, i+1)
		}
	}
	for i := range 240 {
		id := fmt.Sprintf("L1ZvbHVtZXMvQ29taWNzL0RhcmsgTGFudGVybi9UaGUgTG9uZyBBbmQgV2luZGluZyBSb2Fk%03d", i)
		fill(id, fmt.Sprintf("The Long and Winding Road to Nowhere %03d", i), 17)
		switch i % 4 {
		case 0:
			s.finish(id, 1, 5, daysAgo(i/4))
		case 1:
			s.finish(id, 1, 5, daysAgo(100+i))
		case 2:
			s.finish(id, 1, 17, daysAgo(i/4))
		}
		s.session(id, id+"-1", daysAgo(i%30))
	}
	fill("longest", "The Paper Flower Detective", 1000)
	f := s.serve(t)
	f.hits = map[string][]admin.VolumeHit{}
	var all []string
	for _, v := range s.resp.Series {
		all = append(all, v.ID)
		it := admin.ReviewItem{SeriesID: v.ID, State: store.MatchStateAmbiguous, GuessVolumeID: "1", GuessSource: "comicvine",
			GuessName: v.Name, GuessYear: "1999", GuessPublisher: v.Publisher, GuessIssueCount: 17}
		for c := range 30 {
			it.Candidates = append(it.Candidates, admin.VolumeHit{Source: "comicvine", VolumeID: fmt.Sprint(c + 1), Name: v.Name, Year: "1999",
				Publisher: v.Publisher, IssueCount: 17, Description: words, URL: "https://comicvine.gamespot.com/x/4050-1/"})
		}
		f.review = append(f.review, it)
		f.hits["road"] = it.Candidates
	}
	for i := range 5 {
		f.queues = append(f.queues, server.QueueResponse{ID: fmt.Sprint(i), Name: fmt.Sprint("Queue ", i), SeriesIDs: all})
	}
	return f
}

// No answer may crowd out the talk: see maxAnswer.
func TestAnswerSizes(t *testing.T) {
	cs := open(t, largeLibrary(t))
	first := "L1ZvbHVtZXMvQ29taWNzL0RhcmsgTGFudGVybi9UaGUgTG9uZyBBbmQgV2luZGluZyBSb2Fk000"
	for _, c := range []struct {
		name, tool string
		args       map[string]any
	}{
		{"overview", "reading_overview", nil},
		{"find all", "find_series", map[string]any{}},
		{"17 issues", "series_details", map[string]any{"id": first}},
		{"1,000 issues", "series_details", map[string]any{"id": "longest"}},
		{"queues", "reading_queues", nil},
		{"to match", "series_to_match", nil},
		{"search", "search_matches", map[string]any{"series_id": first, "words": "road"}},
	} {
		text, isErr := callRaw(t, cs, c.tool, c.args)
		t.Logf("%-13s %7d bytes", c.name, len(text))
		if isErr || len(text) > maxAnswer {
			t.Errorf("%s: error %v, %d bytes, at most %d", c.name, isErr, len(text), maxAnswer)
		}
	}
}

// What doesn't fit in one answer is in the next: each issue once, in order.
func TestEveryIssueOfALongSeries(t *testing.T) {
	cs := open(t, largeLibrary(t))
	var names []string
	for offset, pages := 0, 0; pages == 0 || offset > 0; pages++ {
		got := call[detailsOut](t, cs, "series_details", map[string]any{"id": "longest", "offset": offset})
		if pages > 10 || (got.Description == "") != (offset > 0) {
			t.Fatalf("page %d, description %q", pages, got.Description)
		}
		for _, i := range got.Issues {
			names = append(names, i.Name)
		}
		offset = got.NextOffset
	}
	if len(names) != 1000 || names[0] >= names[999] || names[500] != "The Paper Flower Detective 501 (1999) (Digital) (Lantern-Scans)" {
		t.Errorf("%d issues, from %q", len(names), names[0])
	}
}

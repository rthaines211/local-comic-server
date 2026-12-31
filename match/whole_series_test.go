package match

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

const longRun = `
INSERT INTO cv_publisher(id, name) VALUES (10, 'Image');
INSERT INTO cv_volume(id, name, start_year, publisher_id, count_of_issues, description)
	VALUES (1, 'Saga', '2012', 10, 72, 'About the series.'), (2, 'Chew', '2009', 10, 60, NULL);
INSERT INTO cv_issue(id, volume_id, name, issue_number, cover_date, description, person_credits)
	VALUES (101, 1, 'One', '1', '2012-03-14', 'About issue one.', '[{"id":7,"name":"Ann First","role":"writer"},{"id":8,"name":"Bo Lines","role":"artist"}]'),
	       (102, 1, 'Two', '2', '2012-04-14', 'About issue two.', '[{"id":8,"name":"Bo Lines","role":"artist, cover"}]'),
	       (120, 1, 'Twenty', '20', '2014-03-14', 'About issue twenty.', '[{"id":9,"name":"Cy Later","role":"writer"},{"id":8,"name":"Bo Lines","role":"artist"}]'),
	       (201, 2, 'One', '1', '2009-03-14', 'Chew, issue one.', NULL);
`

func confirmed(t *testing.T, name string) (*store.Store, *Runner) {
	t.Helper()
	st, err := store.NewStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	folder := t.TempDir() + "/" + name
	if err := st.UpsertSeries(store.Series{ID: "s", Name: name, FolderPath: folder, IssueCount: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceIssues("s", []store.Issue{{ID: "s-1", SeriesID: "s", Filename: name + " 001.cbz", Number: "1"}}); err != nil {
		t.Fatal(err)
	}
	writeCBZ(t, filepath.Join(folder, name+" 001.cbz"), []byte("a page nobody knows"))
	r := NewRunner(st, openCVDump(t, longRun), []string{folder}, func() int64 { return 1 })
	if _, err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Apply("s"); err != nil {
		t.Fatal(err)
	}
	return st, r
}

// Tasks 345 and 370: people who joined later are credited, once each, and the
// text is the series' own.
func TestASeriesGetsEveryoneAndItsOwnText(t *testing.T) {
	st, _ := confirmed(t, "Saga (2012)")
	e, err := st.GetSeriesEnrichment("s")
	if err != nil {
		t.Fatal(err)
	}
	var got []store.Creator
	if err := json.Unmarshal([]byte(e.Creators), &got); err != nil {
		t.Fatal(err)
	}
	want := []store.Creator{{ID: 8, Name: "Bo Lines", Role: "artist, cover"}, {ID: 7, Name: "Ann First", Role: "writer"}, {ID: 9, Name: "Cy Later", Role: "writer"}}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("credits: %+v", got)
	}
	if e.Description != "About the series." {
		t.Errorf("text: %q", e.Description)
	}
	// The comic itself names only those who made it.
	src, err := st.WritebackSource("s-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(src.Creators) != 2 || src.Creators[0].Name != "Ann First" || src.Creators[1].Name != "Bo Lines" {
		t.Errorf("written into the comic: %+v", src.Creators)
	}
}

func TestWithoutATextOfItsOwnTheFirstIssuesIsUsed(t *testing.T) {
	st, _ := confirmed(t, "Chew (2009)")
	e, err := st.GetSeriesEnrichment("s")
	if err != nil {
		t.Fatal(err)
	}
	if e.Description != "Chew, issue one." || e.Creators != "[]" {
		t.Errorf("%+v", e)
	}
}

func TestATypedWriterStaysTheOnlyOne(t *testing.T) {
	st, r := confirmed(t, "Saga (2012)")
	mine := "Dee Typed"
	if err := st.UpdateSeriesMetadata("s", store.SeriesMetadataPatch{Writer: &mine}); err != nil {
		t.Fatal(err)
	}
	if err := r.Apply("s"); err != nil {
		t.Fatal(err)
	}
	e, _ := st.GetSeriesEnrichment("s")
	src, err := st.WritebackSource("s-1")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(src.Creators)
	for _, c := range []string{e.Creators, string(b)} {
		if !strings.Contains(c, mine) || strings.Contains(c, "Ann First") || strings.Contains(c, "Cy Later") || !strings.Contains(c, "Bo Lines") {
			t.Error(c)
		}
	}
}

package store

import (
	"fmt"
	"sync"
	"testing"
)

// A scan, the details reader and the ComicVine worker write at the same time.
// One that read before it wrote used to fail with "database is locked".
func TestWritersWaitForEachOther(t *testing.T) {
	s, err := NewStore(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var wg sync.WaitGroup
	for n := range 4 {
		id := fmt.Sprintf("s%d", n)
		if err := s.UpsertSeries(Series{ID: id, Name: id, FolderPath: "/" + id}); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for i := range 50 {
				issue := Issue{ID: id + "-1", SeriesID: id, Filename: "a 001.cbz", Number: "1"}
				if err := s.ReplaceIssues(id, []Issue{issue}); err != nil {
					t.Errorf("issues: %v", err)
				}
				if err := s.SaveFileDetails(id, "", map[string]FileDetails{issue.ID: {Title: fmt.Sprint(i)}}); err != nil {
					t.Errorf("details: %v", err)
				}
			}
		})
	}
	wg.Wait()
}

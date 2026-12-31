package store

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// A scan, the details reader and the ComicVine worker write while someone reads.
// One that read before it wrote used to fail with "database is locked", and a
// scan then left a series without its comics.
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
		issue := Issue{ID: id + "-1", SeriesID: id, Filename: "a 001.cbz", Number: "1"}
		if err := s.ReplaceIssues(id, []Issue{issue}); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				if err := s.ReplaceIssues(id, []Issue{issue}); err != nil {
					t.Errorf("issues: %v", err)
				}
				if err := s.SaveFileDetails(id, "", map[string]FileDetails{issue.ID: {Title: fmt.Sprint(i)}}); err != nil {
					t.Errorf("details: %v", err)
				}
				start := time.Now()
				if err := s.UpsertProgress(Progress{ComicID: issue.ID, CurrentPage: i, TotalPages: 60}); err != nil {
					t.Errorf("reading place: %v", err)
				}
				if took := time.Since(start); took > 4*time.Second {
					t.Errorf("a reading place took %v to save", took)
				}
			}
		}()
	}
	wg.Wait()
	for n := range 4 {
		if p, err := s.GetProgress(fmt.Sprintf("s%d-1", n)); err != nil || p.CurrentPage != 49 {
			t.Errorf("reading place = %+v, %v", p, err)
		}
	}
}

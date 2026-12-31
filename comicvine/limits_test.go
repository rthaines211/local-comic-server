package comicvine

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// site counts what it's asked, by path, and answers with answer.
func site(t *testing.T, answer func(r *http.Request) string) (*Client, map[string]int) {
	t.Helper()
	asked := map[string]int{}
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[r.URL.Path]++
		fmt.Fprint(w, answer(r))
	}))
	return c, asked
}

func nothing(*http.Request) string { return `{"status_code":1,"results":[]}` }

// ComicVine allows 200 requests per resource, per hour.
func TestEachKindHasItsOwnHour(t *testing.T) {
	c, asked := site(t, nothing)
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	c.limits.now = func() time.Time { return at }

	for i := range 300 {
		at = at.Add(time.Second)
		if _, err := c.RefreshVolumeIssues(i); (err != nil) != (i >= hourly) || err != nil && !(errors.Is(err, ErrSpent) && errors.Is(err, ErrLimit)) {
			t.Fatalf("list %d: %v", i, err)
		}
	}
	if asked["/issues/"] != hourly || c.Available(Lists) != 0 {
		t.Errorf("%d lists asked for, %d left", asked["/issues/"], c.Available(Lists))
	}
	// The lists being used up doesn't hold the searches.
	if c.Available(Searches) != hourly || c.Available(Volumes) != hourly {
		t.Errorf("%d searches and %d volumes left", c.Available(Searches), c.Available(Volumes))
	}
	if _, err := c.SearchVolumes("Saga"); err != nil {
		t.Errorf("search: %v", err)
	}

	// A restart doesn't make ComicVine forget.
	again := New("k", c.cacheDir)
	again.limits.now = c.limits.now
	if again.Available(Lists) != 0 || again.Available(Searches) != hourly-1 {
		t.Errorf("after a restart: %d lists, %d searches", again.Available(Lists), again.Available(Searches))
	}

	// In no hour are there more than hourly: the first ones make room one by one.
	at = at.Add(-300*time.Second + time.Hour + 10*time.Second)
	if n := c.Available(Lists); n != 10 {
		t.Errorf("an hour after the 10th: %d left", n)
	}
	at = at.Add(-30 * 24 * time.Hour) // the clock was wrong
	if n := c.Available(Lists); n != hourly {
		t.Errorf("clock set back: %d left", n)
	}
}

func TestRequestsArePaced(t *testing.T) {
	c, _ := site(t, nothing)
	c.limits.pace = 60 * time.Millisecond
	start := time.Now()
	for i := range 4 {
		if _, err := c.RefreshVolumeIssues(i); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < 180*time.Millisecond {
		t.Errorf("four requests in %v", took)
	}
}

// Task 351: twenty lookups for the library take twenty paces, and a person who
// searches meanwhile waits for one or two, not for all of them.
func TestAPersonDoesNotWaitForTheLibrary(t *testing.T) {
	c, _ := site(t, nothing)
	c.limits.pace = 50 * time.Millisecond
	done := make(chan time.Duration)
	start := time.Now()
	go func() {
		for i := range 20 {
			c.RefreshVolumeIssues(i)
		}
		done <- time.Since(start)
	}()
	time.Sleep(3 * c.limits.pace)
	asked := time.Now()
	if _, err := c.SearchVolumes("Saga"); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(asked); waited > 8*c.limits.pace {
		t.Errorf("a person waited %v", waited)
	}
	if took := <-done; took < 20*c.limits.pace {
		t.Errorf("twenty lookups and a search in %v", took)
	}
}

func TestASearchIsAskedAgainAfterAWeek(t *testing.T) {
	c, asked := site(t, nothing)
	for i, step := range []struct{ days, want int }{{0, 1}, {6, 1}, {8, 2}} {
		c.limits.now = func() time.Time { return time.Now().Add(time.Duration(step.days) * 24 * time.Hour) }
		if _, err := c.SearchVolumes("Brand New"); err != nil || asked["/search/"] != step.want {
			t.Errorf("step %d: %d asked, %v", i, asked["/search/"], err)
		}
	}
}

func TestOnlyTheListOfARunningSeriesIsAskedForAgain(t *testing.T) {
	newest, title, down := map[string]string{}, "", false
	newest["volume:1"] = time.Now().AddDate(0, -1, 0).Format(time.DateOnly)
	newest["volume:2"] = "2012-03-14"
	c, _ := site(t, func(r *http.Request) string {
		if down {
			return "<html>down for maintenance"
		}
		return fmt.Sprintf(`{"status_code":1,"number_of_total_results":1,"results":[{"id":9,"issue_number":"1","name":%q,"cover_date":%q}]}`,
			title, newest[r.URL.Query().Get("filter")])
	})
	list := func(id int) string {
		t.Helper()
		issues, err := c.ListVolumeIssues(id)
		if err != nil || len(issues) != 1 {
			t.Fatalf("%v, %v", issues, err)
		}
		return issues[0].Title
	}
	list(1)
	list(2)
	title = "Added later"
	if got := list(1); got != "" {
		t.Errorf("asked again the same day: %q", got)
	}
	c.limits.now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	down = true
	if got := list(1); got != "" {
		t.Errorf("while ComicVine is down: %q", got)
	}
	down = false
	if got := list(1); got != "Added later" {
		t.Errorf("running series: %q", got)
	}
	if got := list(2); got != "" {
		t.Errorf("finished series was asked for again: %q", got)
	}
}

func TestRunning(t *testing.T) {
	at := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	for date, want := range map[string]bool{"2026-10-01": true, "2027-02-01": true, "2026-05-01": false, "2099-01-01": false, "": false} {
		if got := Running([]Issue{{CoverDate: "2001-01-01"}, {CoverDate: date}}, at); got != want {
			t.Errorf("%q: %v", date, got)
		}
	}
}

func TestIssueVolume(t *testing.T) {
	c, asked := site(t, func(r *http.Request) string {
		if r.URL.Path == "/issue/4000-317966/" {
			return `{"status_code":1,"results":{"id":317966,"volume":{"id":49019,"name":"Saga"}}}`
		}
		return `{"status_code":101,"error":"Object Not Found","results":[]}`
	})
	for range 2 {
		if v, err := c.IssueVolume(317966); v != 49019 || err != nil {
			t.Fatalf("%d, %v", v, err)
		}
	}
	if asked["/issue/4000-317966/"] != 1 {
		t.Errorf("asked %v", asked)
	}
	if _, err := c.IssueVolume(5); err == nil || Outage(err) {
		t.Errorf("an issue ComicVine dropped: %v", err)
	}
}

func TestAnAnswerCutShortOnDiskIsAskedForAgain(t *testing.T) {
	c, asked := site(t, nothing)
	if _, err := c.SearchVolumes("Saga"); err != nil {
		t.Fatal(err)
	}
	want := 1
	for _, bad := range []string{`{"status_co`, "", "null", `{"status_code":1}`} {
		files, _ := filepath.Glob(filepath.Join(c.cacheDir, "*"))
		if len(files) != 2 {
			t.Fatalf("left on disk: %v", files)
		}
		for _, f := range files {
			if !strings.HasSuffix(f, "requests.json") {
				if err := os.WriteFile(f, []byte(bad), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		want++
		for range 2 { // the new answer is kept
			if _, err := c.SearchVolumes("Saga"); err != nil || asked["/search/"] != want {
				t.Errorf("%q: %v, asked %d, want %d", bad, err, asked["/search/"], want)
			}
		}
	}
}

func TestWhenRequestsGoAgain(t *testing.T) {
	now := time.Now()
	l := newLimits(t.TempDir() + "/requests.json")
	l.now, l.pace = func() time.Time { return now }, 0
	for i := range hourly {
		l.sent[Searches] = append(l.sent[Searches], now.Add(time.Duration(i-hourly)*time.Second).UnixMilli())
	}
	if at := l.free(Searches, 20).Sub(now); at < 56*time.Minute || at > 58*time.Minute {
		t.Errorf("20 go in %s", at) // the 20th was sent 161 seconds ago
	}
	if !l.free(Lists, 20).Equal(now) {
		t.Error("lists can go now")
	}
}

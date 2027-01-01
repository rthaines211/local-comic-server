package metron

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func newTestClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New(Login{User: "user", Pass: "pass"}, t.TempDir())
	c.NoPause()
	c.BaseURL = srv.URL
	return c
}

const seriesDetailJSON = `{"id":123,"name":"Saga","sort_name":"Saga","volume":1,
	"year_began":2012,"desc":"Space opera.","issue_count":66,
	"publisher":{"id":7,"name":"Image"},"cv_id":49019}`

const issueDetailJSON = `{"id":456,"series":{"id":123,"name":"Saga"},"number":"1",
	"name":["Chapter One"],"cover_date":"2012-03-14","desc":"First issue.",
	"cv_id":317966,
	"credits":[{"id":1,"creator":"Brian K. Vaughan","role":[{"id":1,"name":"Writer"}]},
	           {"id":2,"creator":"Fiona Staples","role":[{"id":2,"name":"Artist"},{"id":3,"name":"Cover"}]}]}`

func TestGetSeries(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "user" || p != "pass" {
			t.Errorf("missing/wrong basic auth: %q %q", u, p)
		}
		if r.URL.Path != "/series/123/" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, seriesDetailJSON)
	}))
	s, err := c.GetSeries(123)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Saga" || s.YearBegan != 2012 || s.Publisher != "Image" ||
		s.CVID != 49019 || s.Desc != "Space opera." {
		t.Errorf("bad parse: %+v", s)
	}
}

func TestSeriesByCVID(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/series/" && r.URL.Query().Get("cv_id") == "49019":
			fmt.Fprint(w, `{"count":1,"next":null,"previous":null,
				"results":[{"id":123,"series":"Saga (2012)","year_began":2012,"issue_count":66}]}`)
		case r.URL.Path == "/series/123/":
			fmt.Fprint(w, seriesDetailJSON)
		default:
			http.NotFound(w, r)
		}
	}))
	s, err := c.SeriesByCVID(49019)
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != 123 || s.CVID != 49019 {
		t.Errorf("bad resolve: %+v", s)
	}
}

func TestSeriesByCVIDNotFound(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"count":0,"next":null,"previous":null,"results":[]}`)
	}))
	if _, err := c.SeriesByCVID(1); err != ErrNotFound {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestListSeriesIssuesPaginates(t *testing.T) {
	page := 0
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page++
		if page == 1 {
			fmt.Fprint(w, `{"count":2,"next":"http://x/issue/?page=2","previous":null,
				"results":[{"id":456,"issue":"Saga (2012) #1","number":"1","cover_date":"2012-03-14"}]}`)
			return
		}
		fmt.Fprint(w, `{"count":2,"next":null,"previous":null,
			"results":[{"id":457,"issue":"Saga (2012) #2","number":"2","cover_date":"2012-04-11"}]}`)
	}))
	issues, err := c.ListSeriesIssues(123)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 || issues[0].Number != "1" || issues[1].Number != "2" {
		t.Errorf("pagination broke: %+v", issues)
	}
}

func TestGetIssueCredits(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, issueDetailJSON)
	}))
	iss, err := c.GetIssue(456)
	if err != nil {
		t.Fatal(err)
	}
	if iss.CVID != 317966 || iss.Title != "Chapter One" || iss.CoverDate != "2012-03-14" {
		t.Errorf("bad parse: %+v", iss)
	}
	if len(iss.Credits) != 2 || iss.Credits[0].Creator != "Brian K. Vaughan" ||
		iss.Credits[0].Roles[0] != "writer" || iss.Credits[1].Roles[1] != "cover" {
		t.Errorf("credits: %+v", iss.Credits)
	}
}

func TestDiskCache(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprint(w, seriesDetailJSON)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	c := New(Login{User: "user", Pass: "pass"}, dir)
	c.NoPause()
	c.BaseURL = srv.URL
	if _, err := c.GetSeries(123); err != nil {
		t.Fatal(err)
	}
	c2 := New(Login{User: "user", Pass: "pass"}, dir)
	c2.NoPause()
	c2.BaseURL = srv.URL
	if _, err := c2.GetSeries(123); err != nil {
		t.Fatal(err)
	}
	if hits != 1 {
		t.Errorf("second call must come from disk cache, got %d HTTP hits", hits)
	}
}

// TestRecordLiveFixtures hits the real Metron API and writes testdata/*.json.
// It runs only with real creds in the env and asserts the parsed fields are
// non-empty — if Metron's field names drift from our json tags, this fails
// loudly. Run once during implementation: the recorded files document the
// real shapes.
func TestRecordLiveFixtures(t *testing.T) {
	token := os.Getenv("GUTTER_METRON_TOKEN")
	if token == "" {
		t.Skip("GUTTER_METRON_TOKEN not set")
	}
	c := New(Login{Token: token}, "testdata/livecache")
	s, err := c.SeriesByCVID(49019) // Saga (2012)
	if err != nil {
		t.Fatalf("SeriesByCVID: %v", err)
	}
	if s.Name == "" || s.YearBegan == 0 || s.Publisher == "" || s.CVID != 49019 {
		t.Errorf("series fields empty — fix json tags to match testdata/livecache/*.json: %+v", s)
	}
	issues, err := c.ListSeriesIssues(s.ID)
	if err != nil || len(issues) == 0 {
		t.Fatalf("ListSeriesIssues: %v (%d)", err, len(issues))
	}
	iss, err := c.GetIssue(issues[0].ID)
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if iss.Number == "" || iss.CoverDate == "" || len(iss.Credits) == 0 || iss.CVID == 0 {
		t.Errorf("issue fields empty — fix json tags to match testdata/livecache/*.json: %+v", iss)
	}
}

func TestTokenIsSentAsBearer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer abc" {
			t.Errorf("Authorization = %q", got)
		}
		fmt.Fprint(w, seriesDetailJSON)
	}))
	t.Cleanup(srv.Close)
	c := New(Login{Token: "abc", User: "u", Pass: "p"}, t.TempDir())
	c.BaseURL = srv.URL
	if _, err := c.GetSeries(123); err != nil {
		t.Fatal(err)
	}
}

// clocked is a client with a clock of its own, which a pause moves on.
func clocked(t *testing.T, h http.HandlerFunc) (c *Client, slept *time.Duration, now *time.Time) {
	c = newTestClient(t, h)
	at, sum := time.Unix(1_800_000_000, 0), time.Duration(0)
	c.pace.every = every
	c.pace.now = func() time.Time { return at }
	c.pace.sleep = func(d time.Duration) { at, sum = at.Add(d), sum+d }
	return c, &sum, &at
}

func TestStaysUnderMetronsMinute(t *testing.T) {
	c, slept, _ := clocked(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, seriesDetailJSON) })
	for i := range 21 {
		if _, err := c.GetSeries(i + 1); err != nil {
			t.Fatal(err)
		}
	}
	if *slept < time.Minute {
		t.Errorf("21 requests took %v, Metron allows 20 a minute", *slept)
	}
}

func TestPausesWhenMetronSaysSo(t *testing.T) {
	asked := 0
	answer := func(http.ResponseWriter) {}
	c, slept, now := clocked(t, func(w http.ResponseWriter, r *http.Request) {
		asked++
		answer(w)
	})
	ok := func(w http.ResponseWriter) { fmt.Fprint(w, seriesDetailJSON) }

	answer = func(w http.ResponseWriter) {
		w.Header().Set("X-RateLimit-Burst-Remaining", "0")
		w.Header().Set("X-RateLimit-Burst-Reset", fmt.Sprint(now.Add(40*time.Second).Unix()))
		ok(w)
	}
	if _, err := c.GetSeries(1); err != nil {
		t.Fatal(err)
	}
	answer = ok
	if _, err := c.GetSeries(2); err != nil || *slept < 40*time.Second {
		t.Fatalf("waited %v, %v; the minute was used up for 40s more", *slept, err)
	}

	answer = func(w http.ResponseWriter) {
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
	}
	if _, err := c.GetSeries(3); !errors.Is(err, ErrLimit) {
		t.Fatalf("err = %v", err)
	}
	was := asked
	answer = ok
	if _, err := c.GetSeries(4); !errors.Is(err, ErrLimit) || asked != was {
		t.Fatalf("err = %v, %d more requests during the pause", err, asked-was)
	}
	*now = now.Add(3 * time.Hour)
	if _, err := c.GetSeries(4); err != nil {
		t.Fatalf("after the pause: %v", err)
	}
}

// An answer grows old, and an old one is better than none.
func TestSavedAnswersAge(t *testing.T) {
	asked, down := 0, false
	c, _, now := clocked(t, func(w http.ResponseWriter, r *http.Request) {
		asked++
		if down {
			http.Error(w, "away", http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, seriesDetailJSON)
	})
	*now = time.Now()
	get := func(want int) {
		t.Helper()
		if _, err := c.GetSeries(1); err != nil || asked != want {
			t.Fatalf("asked %d times, %v; want %d", asked, err, want)
		}
	}
	get(1)
	get(1)
	*now = now.Add(detailAge + time.Hour)
	down = true
	get(2)
	if _, err := c.GetSeries(2); !errors.Is(err, ErrDown) || !Outage(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestRefusedAccount(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	if _, err := c.GetSeries(1); !errors.Is(err, ErrKey) {
		t.Fatalf("err = %v", err)
	}
}

// A filter Metron doesn't know it ignores, and then lists everything.
func TestSeriesOfAnotherVolumeIsntTaken(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/series/" {
			fmt.Fprint(w, `{"count":1,"next":null,"results":[{"id":123}]}`)
			return
		}
		fmt.Fprint(w, seriesDetailJSON)
	}))
	if _, err := c.SeriesByCVID(5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

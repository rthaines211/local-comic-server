// Package testvine stands in for ComicVine in tests of names many volumes have.
package testvine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
)

// Site answers searches the way ComicVine was seen to on 2026-12-31: at most
// 100 at a time, volumes named just what was asked for first, further pages by
// page and not by offset. Any of the words is enough. That names with more of
// the words come before others is a guess, and so are that accents don't matter
// and that it looks in the other names of a volume.
type Site struct {
	mu     sync.Mutex // it is asked while a test still adds to it
	Vols   []comicvine.Volume
	Asked  []string                    // the searches
	Issues map[int][]comicvine.Issue   // by volume
	People map[int][]comicvine.Creator // by issue
	Arcs   map[int][]comicvine.Named   // by issue
	Down   bool                        // it doesn't answer
	Others int                         // questions that weren't searches
}

// Add makes a volume and returns its id.
func (s *Site) Add(name string, year, issues int, publisher string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := len(s.Vols) + 1
	s.Vols = append(s.Vols, comicvine.Volume{ID: id, Name: name, StartYear: year, CountOfIssues: issues, Publisher: publisher})
	return id
}

// AddBatmen makes 72 volumes named Batman, DC's of 2016 38th as ComicVine had
// it, and more with other names than fit on a page.
func (s *Site) AddBatmen() (dc2016, dc2011 int) {
	s.Add("Batman", 1940, 716, "DC Comics")
	dc2011 = s.Add("Batman", 2011, 53, "DC Comics")
	for i := range 35 {
		s.Add("Batman", 1950+i, 3+i%9, "Elsewhere")
	}
	dc2016 = s.Add("Batman", 2016, 163, "DC Comics")
	for i := range 34 {
		s.Add("Batman", 1985+i%24, 2+i%7, "Elsewhere")
	}
	for i := range 150 {
		s.Add(fmt.Sprintf("Batman: Tale %d", i), 1990+i%30, 1+i%6, "DC Comics")
	}
	for i := range 110 {
		s.Add(fmt.Sprintf("Convention 2016 Guide %d", i), 2016, 1, "Elsewhere")
	}
	return dc2016, dc2011
}

const notFound = `{"error":"Object Not Found","status_code":101,"results":[]}`

// AddIssues gives a volume issues 1 to n.
func (s *Site) AddIssues(volume, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Issues == nil {
		s.Issues = map[int][]comicvine.Issue{}
	}
	for i := 1; i <= n; i++ {
		s.Issues[volume] = append(s.Issues[volume], comicvine.Issue{ID: volume*1000 + i, Number: strconv.Itoa(i),
			Title: fmt.Sprintf("Part %d", i), CoverDate: "2012-05-01"})
	}
}

// SetIssues gives a volume these issues.
func (s *Site) SetIssues(volume int, issues ...comicvine.Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Issues == nil {
		s.Issues = map[int][]comicvine.Issue{}
	}
	s.Issues[volume] = issues
}

// Client is a ComicVine client that asks the site.
func (s *Site) Client(t *testing.T) *comicvine.Client {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c := comicvine.New("k", t.TempDir())
	c.NoPause()
	c.BaseURL = srv.URL
	return c
}

func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	if r.URL.Path != "/search/" {
		s.Others++
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/issue/4000-"); ok {
		n, _ := strconv.Atoi(strings.Trim(id, "/"))
		for vol, list := range s.Issues {
			for _, i := range list {
				if i.ID == n {
					json.NewEncoder(w).Encode(map[string]any{"status_code": 1, "results": map[string]any{"id": n, "volume": map[string]int{"id": vol},
						"person_credits": s.People[n], "story_arc_credits": s.Arcs[n]}})
					return
				}
			}
		}
		fmt.Fprint(w, notFound)
		return
	}
	if r.URL.Path == "/issues/" {
		n, _ := strconv.Atoi(strings.TrimPrefix(q.Get("filter"), "volume:"))
		var list []string
		for _, i := range s.Issues[n] {
			list = append(list, fmt.Sprintf(`{"id":%d,"issue_number":%q,"name":%q,"description":%q,"cover_date":%q}`, i.ID, i.Number, i.Title, i.Summary, i.CoverDate))
		}
		fmt.Fprintf(w, `{"status_code":1,"number_of_total_results":%d,"results":[%s]}`, len(list), strings.Join(list, ","))
		return
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/volume/4050-"); ok {
		n, _ := strconv.Atoi(strings.Trim(id, "/"))
		if n < 1 || n > len(s.Vols) {
			fmt.Fprint(w, notFound)
			return
		}
		fmt.Fprintf(w, `{"status_code":1,"results":%s}`, volume(s.Vols[n-1]))
		return
	}
	if r.URL.Path != "/search/" {
		fmt.Fprint(w, `{"status_code":1,"results":[]}`)
		return
	}
	s.Asked = append(s.Asked, q.Get("query"))
	words := strings.Fields(parse.Fold(q.Get("query")))
	ranks := make([][]string, len(words)+2)
	total := 0
	for _, v := range s.Vols {
		name, n := parse.Fold(v.Name), 0
		all := parse.Fold(strings.Join(append([]string{v.Name}, v.Aliases...), "\n"))
		for _, word := range words {
			if strings.Contains(all, word) {
				n++
			}
		}
		if n == 0 {
			continue
		}
		if name == strings.Join(words, " ") {
			n++
		}
		ranks[len(words)+1-n] = append(ranks[len(words)+1-n], volume(v))
		total++
	}
	var hits []string
	for _, r := range ranks {
		hits = append(hits, r...)
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	limit = min(limit, 100)
	page, _ := strconv.Atoi(q.Get("page"))
	from := min(total, (max(page, 1)-1)*limit)
	fmt.Fprintf(w, `{"status_code":1,"number_of_total_results":%d,"results":[%s]}`,
		total, strings.Join(hits[from:min(total, from+limit)], ","))
}

func volume(v comicvine.Volume) string {
	return fmt.Sprintf(`{"id":%d,"name":%q,"start_year":"%d","publisher":{"name":%q},"count_of_issues":%d,"description":%q,"aliases":%q,"image":{"medium_url":%q}}`,
		v.ID, v.Name, v.StartYear, v.Publisher, v.CountOfIssues, v.Description, strings.Join(v.Aliases, "\r\n"), v.CoverURL)
}

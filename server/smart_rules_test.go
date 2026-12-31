package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// askJSON sends one request through the server's own routes.
func askJSON(t *testing.T, srv *Server, method, path, body string, into any) int {
	t.Helper()
	w := httptest.NewRecorder()
	srv.NewRouter().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	if into != nil {
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
	}
	return w.Code
}

// ruledLibraryFixture is five series that differ in all a rule can be about.
func ruledLibraryFixture(t *testing.T) *Server {
	t.Helper()
	srv := newTestServer(t)
	st := srv.Store
	for _, sr := range []struct {
		id, name, folder, ending string
		read                     int // days ago, 0 = never
	}{
		{"batman", "Batman", "/Users/star/Comics/DC/Batman (2016)", "cbz", 3},
		{"saga", "Saga", "/Users/star/Comics/Image/Saga", "CBR", 100},
		{"starwars", "Star Wars", "/Users/star/Comics/Marvel/Star Wars", "pdf", 0},
		{"elephant", "L'Éléphant", "/Users/star/Comics/Marvel/Star Wars/Éléphant", "epub", 0},
		{"marvels", "Marvels", "/Users/star/Comics/Marvels", "zip", 0},
	} {
		if err := st.UpsertSeries(store.Series{ID: sr.id, Name: sr.name, FolderPath: sr.folder, IssueCount: 1}); err != nil {
			t.Fatal(err)
		}
		if err := st.ReplaceIssues(sr.id, []store.Issue{{ID: sr.id + "-1", SeriesID: sr.id, Filename: "001." + sr.ending}}); err != nil {
			t.Fatal(err)
		}
		if sr.read > 0 {
			at := time.Now().AddDate(0, 0, -sr.read).UnixMilli()
			if err := st.UpsertProgress(store.Progress{ComicID: sr.id + "-1", CurrentPage: 4, TotalPages: 20, ReadAt: &at}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return srv
}

func rulesJSON(match string, rules ...[3]string) string {
	out := []string{}
	for _, r := range rules {
		b, _ := json.Marshal(smartFilterCondition{r[0], r[1], r[2]})
		out = append(out, string(b))
	}
	return fmt.Sprintf(`{"name":"L","match":%q,"conditions":[%s]}`, match, strings.Join(out, ","))
}

// seriesOf saves a list and gives what is in it, and checks that the preview and
// /sync say the same.
func seriesOf(t *testing.T, srv *Server, list string) []string {
	t.Helper()
	var made struct {
		ID    int
		Error string
	}
	if code := askJSON(t, srv, "POST", "/smart-filters", list, &made); code != 201 {
		t.Fatalf("%s: %d %s", list, code, made.Error)
	}
	var got []LibrarySeriesResponse
	askJSON(t, srv, "GET", fmt.Sprintf("/smart-filters/%d/series", made.ID), "", &got)
	ids := []string{}
	for _, sr := range got {
		ids = append(ids, sr.ID)
	}
	var seen struct{ Count int }
	askJSON(t, srv, "POST", "/smart-filters/preview", list, &seen)
	if seen.Count != len(ids) {
		t.Errorf("%s: the preview says %d, the list has %d", list, seen.Count, len(ids))
	}
	var sync SyncResponse
	askJSON(t, srv, "GET", "/sync?since=0&with=lists", "", &sync)
	for _, l := range sync.Lists.SmartLists {
		if l.ID == made.ID && !slices.Equal(l.SeriesIDs, ids) {
			t.Errorf("%s: a device gets %v", list, l.SeriesIDs)
		}
	}
	slices.Sort(ids)
	return ids
}

func TestNewSmartListRules(t *testing.T) {
	srv := ruledLibraryFixture(t)
	was := store.LibraryRoots()
	store.SetLibraryRoots([]string{"/Users/star/Comics"})
	t.Cleanup(func() { store.SetLibraryRoots(was) })
	for _, c := range []struct {
		rule [3]string
		want string
	}{
		{[3]string{"name", "eq", "batman"}, "batman"},
		{[3]string{"name", "contains", "star"}, "starwars"},
		{[3]string{"name", "contains", "elephant"}, "elephant"}, // without its accents
		{[3]string{"name", "neq", "Saga"}, "batman elephant marvels starwars"},
		{[3]string{"name", "any_of", "Saga | Batman"}, "batman saga"},
		// A folder and all in it, by whole names: Marvels isn't in Marvel.
		{[3]string{"folder", "eq", "Marvel"}, "elephant starwars"},
		{[3]string{"folder", "eq", "marvel/star wars/"}, "elephant starwars"},
		{[3]string{"folder", "eq", "/Users/star/Comics/Marvel"}, "elephant starwars"},
		{[3]string{"folder", "eq", "Comics"}, "batman elephant marvels saga starwars"},
		{[3]string{"folder", "eq", "star"}, ""}, // above the comics folder
		{[3]string{"folder", "neq", "Marvel"}, "batman marvels saga"},
		{[3]string{"folder", "contains", "star"}, "elephant starwars"},
		{[3]string{"folder", "any_of", "DC|Image"}, "batman saga"},
		{[3]string{"file_type", "eq", "cbr"}, "saga"},
		{[3]string{"file_type", "eq", ".CBZ"}, "batman marvels"}, // a zip is one too
		{[3]string{"file_type", "neq", "cbz"}, "elephant saga starwars"},
		{[3]string{"file_type", "any_of", "PDF|ePub"}, "elephant starwars"},
		{[3]string{"last_read", "within_days", "7"}, "batman"},
		{[3]string{"last_read", "within_days", "365"}, "batman saga"},
		{[3]string{"last_read", "not_within_days", "30"}, "saga"}, // not what was never read
		{[3]string{"date_added", "not_within_days", "30"}, ""},
	} {
		if got := strings.Join(seriesOf(t, srv, rulesJSON("", c.rule)), " "); got != c.want {
			t.Errorf("%v: %q, want %q", c.rule, got, c.want)
		}
	}
}

func TestSmartListAnyOrAll(t *testing.T) {
	srv := ruledLibraryFixture(t)
	two := [][3]string{{"name", "eq", "Saga"}, {"file_type", "eq", "pdf"}}
	for match, want := range map[string]string{"any": "saga starwars", "all": "", "": ""} {
		if got := strings.Join(seriesOf(t, srv, rulesJSON(match, two...)), " "); got != want {
			t.Errorf("match %q: %q, want %q", match, got, want)
		}
	}
	// Without rules every series is in it, either way.
	for _, match := range []string{"any", "all"} {
		if got := seriesOf(t, srv, rulesJSON(match)); len(got) != 5 {
			t.Errorf("no rules, match %q: %v", match, got)
		}
	}

	// An app that doesn't know of it changes the name and leaves it at "any"; a
	// delete that is taken back keeps it too.
	var made struct{ ID int }
	askJSON(t, srv, "POST", "/smart-filters", rulesJSON("any", two...), &made)
	path := fmt.Sprintf("/smart-filters/%d", made.ID)
	askJSON(t, srv, "PUT", path, strings.Replace(rulesJSON("", two...), `"match":"",`, "", 1), nil)
	if f, err := srv.Store.GetSmartFilter(made.ID); err != nil || f.Match != "any" {
		t.Errorf("after an older app: %+v %v", f, err)
	}
	var gone struct{ Deleted json.RawMessage }
	askJSON(t, srv, "DELETE", path, "", &gone)
	if code := askJSON(t, srv, "POST", "/smart-filters/restore", string(gone.Deleted), nil); code != 200 {
		t.Errorf("restore: %d", code)
	}
	if f, err := srv.Store.GetSmartFilter(made.ID); err != nil || f.Match != "any" {
		t.Errorf("after Undo: %+v %v", f, err)
	}
	askJSON(t, srv, "PUT", path, rulesJSON("all", two...), nil)
	if f, _ := srv.Store.GetSmartFilter(made.ID); f.Match != "all" {
		t.Errorf("turned back to all: %+v", f)
	}
	if code := askJSON(t, srv, "POST", "/smart-filters", rulesJSON("some", two...), nil); code != 400 {
		t.Errorf("match some: %d", code)
	}
}

func TestSmartListRefusesRulesThatNeverFit(t *testing.T) {
	srv := newTestServer(t)
	var made struct{ ID int }
	askJSON(t, srv, "POST", "/smart-filters", rulesJSON("", [3]string{"year", "gte", "1990"}), &made)
	for _, c := range []struct {
		rule [3]string
		says string // "" = it is taken
	}{
		{[3]string{"issue_count", "gte", "ten"}, "isn't a number of issues"},
		{[3]string{"issue_count", "eq", "4.5"}, "isn't a number of issues"},
		{[3]string{"issue_count", "lt", "0"}, "No series has"},
		{[3]string{"issue_count", "eq", "-3"}, "No series has"},
		{[3]string{"issue_count", "gte", " 12 "}, ""},
		{[3]string{"issue_count", "any_of", "4|six"}, "isn't a number of issues"},
		{[3]string{"year", "eq", "86"}, "all four digits"},
		{[3]string{"year", "lt", "the nineties"}, "all four digits"},
		{[3]string{"year", "gt", "19999"}, "all four digits"},
		{[3]string{"year", "gte", "0"}, ""}, // any year that is known
		{[3]string{"status", "eq", "finished"}, "Unread, In Progress or Read"},
		{[3]string{"status", "eq", "In Progress"}, ""},
		{[3]string{"status", "contains", "read"}, "can't be"},
		{[3]string{"date_added", "within_days", "a week"}, "number of days"},
		{[3]string{"date_added", "within_days", "0"}, "number of days"},
		{[3]string{"date_added", "eq", "7"}, "can't be"},
		{[3]string{"last_read", "within_days", "7"}, ""},
		{[3]string{"file_type", "eq", "docx"}, "isn't a type of comic file"},
		{[3]string{"publisher", "eq", "  "}, "The rule about the publisher is empty"},
		{[3]string{"publisher", "any_of", " | "}, "The rule about the publisher is empty"},
		{[3]string{"publisher", "gte", "DC"}, "can't be"},
		{[3]string{"penciller", "eq", ""}, "The rule about the artist is empty"},
		{[3]string{"colour", "eq", "red"}, "has no rule about"},
	} {
		for _, to := range [][2]string{{"POST", "/smart-filters"}, {"PUT", fmt.Sprintf("/smart-filters/%d", made.ID)}, {"POST", "/smart-filters/preview"}} {
			var said struct {
				Error string
				Rule  int
			}
			code := askJSON(t, srv, to[0], to[1], rulesJSON("", [3]string{"status", "eq", "unread"}, c.rule), &said)
			if c.says == "" && code >= 300 {
				t.Errorf("%s %v: refused, %s", to, c.rule, said.Error)
			}
			if c.says != "" && (code != http.StatusBadRequest || !strings.Contains(said.Error, c.says) || said.Rule != 1) {
				t.Errorf("%s %v: %d %+v, want %q about rule 1", to, c.rule, code, said, c.says)
			}
		}
	}
	if code := askJSON(t, srv, "PUT", fmt.Sprintf("/smart-filters/%d", made.ID), `{"name":" ","conditions":[]}`, nil); code != 400 {
		t.Errorf("no name: %d", code)
	}
}

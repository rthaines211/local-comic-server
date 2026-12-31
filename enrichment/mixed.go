package enrichment

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// One folder can hold two series of one name: the Daredevil of 1998 and that of 2011,
// each with an issue 1. No volume is right for both.

// clash is two comics of one number that can't be the same issue, and what says so.
type clash struct {
	number, a, b string
}

// fileYears is when each comic of a series came out, by its own details.
func fileYears(st *store.Store, seriesID string) (map[string]int, error) {
	details, err := st.ListFileDetails(seriesID)
	if err != nil {
		return nil, err
	}
	years := map[string]int{}
	for id, d := range details {
		if y := yearOf(d.Date); y > 0 {
			years[id] = y
		}
	}
	return years, nil
}

func yearOf(date string) int {
	y, _ := strconv.Atoi(date[:min(len(date), 4)])
	return y
}

// near is whether two years can be of one comic: the name can have the one after or
// before the cover's.
func near(a, b int) bool { return a > 0 && b > 0 && a-b <= 1 && b-a <= 1 }

// clashes goes through the comics of one number that are of different series, by a
// year two or more apart or another volume in their names. years is of their details,
// and gets those of their names, which come first.
func clashes(s *store.Series, issues []store.Issue, years map[string]int, found func(clash, store.Issue, store.Issue)) {
	k := kindsOf(s, issues)
	title := titleFor(s, issues)
	type comic struct {
		store.Issue
		volume string
	}
	have := map[string][]comic{}
	for _, i := range issues {
		c := copyFrom(i.Filename, title)
		if y, _ := strconv.Atoi(c.year); y > 0 {
			years[i.ID] = y
		}
		number := parse.WithoutVariant(NormalizeIssueNumber(i.Number))
		if number == "" || !k.own(i.ID) {
			continue
		}
		this := comic{i, c.volume}
		for _, o := range have[number] {
			x, y := years[o.ID], years[i.ID]
			switch {
			case x > 0 && y > 0:
				if !near(x, y) {
					found(clash{number, strconv.Itoa(min(x, y)), strconv.Itoa(max(x, y))}, o.Issue, i)
				}
			case o.volume != "" && this.volume != "" && o.volume != this.volume:
				found(clash{number, "volume " + o.volume, "volume " + this.volume}, o.Issue, i)
			}
		}
		have[number] = append(have[number], this)
	}
}

func clashOf(s *store.Series, issues []store.Issue, years map[string]int) (first clash, ok bool) {
	clashes(s, issues, years, func(c clash, _, _ store.Issue) {
		if !ok {
			first, ok = c, true
		}
	})
	return first, ok
}

func clashing(s *store.Series, issues []store.Issue, years map[string]int) map[string]bool {
	out := map[string]bool{}
	clashes(s, issues, years, func(_ clash, a, b store.Issue) { out[a.ID], out[b.ID] = true, true })
	return out
}

// MixedReason says that a series' folder holds two series, "" when it doesn't.
func MixedReason(st *store.Store, s *store.Series) (string, error) {
	issues, err := st.ListIssues(s.ID)
	if err != nil {
		return "", err
	}
	years, err := fileYears(st, s.ID)
	if err != nil {
		return "", err
	}
	c, ok := clashOf(s, issues, years)
	if !ok {
		return "", nil
	}
	return fmt.Sprintf("There are two number %ss in this folder, from %s and %s, so it looks like two different series. "+
		"Give each its own folder and scan again, and LCS can match both.", c.number, c.a, c.b), nil
}

// singleIssues is whether a volume is of single issues, which come out every month or
// two. The books of a series are further apart.
func singleIssues(name string, vines []comicvine.Issue) bool {
	if parse.ParseFile(name).IsCollection {
		return false
	}
	var days []time.Time
	for _, v := range vines {
		if d, err := time.Parse(time.DateOnly, v.CoverDate); err == nil {
			days = append(days, d)
		}
	}
	if len(days) < 3 {
		return false
	}
	slices.SortFunc(days, time.Time.Compare)
	apart := make([]time.Duration, len(days)-1)
	for i := range apart {
		apart[i] = days[i+1].Sub(days[i])
	}
	slices.Sort(apart)
	return apart[len(apart)/2] < 75*24*time.Hour
}

// OtherRun tells whether an issue out on a date is of the other of the two series that a
// folder holds than one of its comics. It is never so for a folder of one series.
func OtherRun(st *store.Store, s *store.Series, issues []store.Issue) (func(comic, date string) bool, error) {
	years, err := fileYears(st, s.ID)
	if err != nil {
		return nil, err
	}
	clashing := clashing(s, issues, years)
	return func(comic, date string) bool { return clashing[comic] && !near(years[comic], yearOf(date)) }, nil
}

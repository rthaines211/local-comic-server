package enrichment

import (
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
)

// What a person decides about a match. None of it touches a comic file or
// reading progress: a match is only what the store says about a series.

// typedYearRe is a year at the end of a search: "Batman 2016", "Batman (2016)".
var typedYearRe = regexp.MustCompile(`^(.*\S)\s+(\(?)((?:19|20)\d\d)\)?$`)

// Typed is what a person's search can mean. Without a year at its end that's
// just the name. With one it's also a series of the name before it that began
// that year; first the words as they stand, since Blade Runner 2019 is a name.
// known is the series it's for, or nil. No meanings: nothing to order by.
func Typed(query string, known *Wanted) []Wanted {
	var out []Wanted
	if known != nil {
		w := *known
		w.Name = query
		out = append(out, w)
	}
	m := typedYearRe.FindStringSubmatch(query)
	if m == nil {
		return out
	}
	year, _ := strconv.Atoi(m[3])
	if year > time.Now().Year()+1 { // Spider-Man 2099
		return out
	}
	w := Wanted{Name: m[1], Year: year}
	if known != nil {
		w.Issues = known.Issues
	}
	if m[2] != "" { // in brackets it's never part of the name
		return []Wanted{w}
	}
	return append(out, w)
}

// Likeliest orders what a search found by the meaning each fits best.
func Likeliest[T any](meanings []Wanted, list []T, facts func(T) Facts) {
	best := func(v T) int {
		f := meanings[0].Fit(facts(v))
		for _, w := range meanings[1:] {
			f = max(f, w.Fit(facts(v)))
		}
		return f
	}
	sort.SliceStable(list, func(i, j int) bool { return best(list[i]) > best(list[j]) })
}

// Search looks volumes up for a person, in ComicVine's order. A year at the
// end is only one more word to ComicVine, so the name is looked up without it
// too.
func (w *Worker) Search(query string) ([]Candidate, error) {
	if w.Client.Available(comicvine.Searches) < 1 {
		return nil, comicvine.ErrLimit
	}
	vols, err := w.Client.SearchVolumes(query)
	if w.note(err) != nil {
		return nil, err
	}
	if m := Typed(query, nil); len(m) > 0 && w.Client.Available(comicvine.Searches) > 0 {
		more, err := w.Client.SearchVolumes(m[0].Name)
		if w.note(err) != nil {
			return nil, err
		}
		have := map[int]bool{}
		for _, v := range vols {
			have[v.ID] = true
		}
		for _, v := range more {
			if !have[v.ID] {
				vols = append(vols, v)
			}
		}
	}
	out := make([]Candidate, 0, len(vols))
	for _, v := range vols {
		out = append(out, NewCandidate(v))
	}
	return out, nil
}

// Pick makes volumeID the series' match, in place of any it has. Nothing
// changes unless ComicVine answers.
func (w *Worker) Pick(seriesID string, volumeID int) error {
	if _, err := w.Store.GetSeries(seriesID); err != nil {
		return err
	}
	if w.Client.Available(comicvine.Volumes) < 1 || w.Client.Available(comicvine.Lists) < 1 {
		return comicvine.ErrLimit
	}
	vd, vines, err := w.fetch(volumeID)
	if err != nil {
		return err
	}
	w.writes.Lock()
	defer w.writes.Unlock()
	// Before the old details go, so the worker leaves the series alone even if
	// this stops halfway.
	if err := w.Store.SetEnrichmentState(seriesID, "enriched", volumeID); err != nil {
		return err
	}
	if err := w.Store.ClearMatchDetails(seriesID); err != nil {
		return err
	}
	return w.save(seriesID, vd, vines, "confirmed")
}

// NoMatch leaves the series without a match, and out of the Inbox.
func (w *Worker) NoMatch(seriesID string) error { return w.clear(seriesID, "skipped") }

// Reset takes the match off and puts the series back in the Inbox.
func (w *Worker) Reset(seriesID string) error {
	status := "unmatched"
	if st, err := w.Store.GetEnrichmentState(seriesID); err == nil && st.Candidates != "[]" && st.Candidates != "" {
		status = "pending_review"
	}
	return w.clear(seriesID, status)
}

func (w *Worker) clear(seriesID, status string) error {
	if _, err := w.Store.GetSeries(seriesID); err != nil {
		return err
	}
	w.writes.Lock()
	defer w.writes.Unlock()
	if err := w.Store.SetEnrichmentState(seriesID, status, 0); err != nil {
		return err
	}
	if err := w.Store.ClearMatchDetails(seriesID); err != nil {
		return err
	}
	return w.Store.TouchSeries(seriesID)
}

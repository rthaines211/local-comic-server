package enrichment

import (
	"errors"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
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
		w.Issues, w.Language = known.Issues, known.Language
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
	vols, err := w.asked(query)
	if err != nil && !spent(err) {
		return nil, err
	}
	var also []string
	name := query
	if m := Typed(query, nil); len(m) > 0 {
		name = m[0].Name
		also = append(also, name)
	}
	if full := parse.InFull(name); full != name { // it finds no Doctor for Dr.
		also = append(also, full)
	}
	for _, name := range also {
		more, merr := w.asked(name)
		if merr != nil && !spent(merr) {
			return nil, merr
		}
		if merr == nil {
			err = nil // half an answer is better than none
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
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(vols))
	for _, v := range vols {
		out = append(out, NewCandidate(v))
	}
	return out, nil
}

// asked is what ComicVine finds for a name, from what it said before when that's not
// long ago: then it works with the hour's lookups used up too.
func (w *Worker) asked(name string) ([]comicvine.Volume, error) {
	vols, err := w.Client.SearchVolumes(name)
	if !spent(err) { // nobody was asked then
		w.note(err)
	}
	return vols, err
}

// ErrNoneOfThem is for a volume that has none of the comics' issues.
var ErrNoneOfThem = errors.New("that series has none of the issues in the folder")

// Pick makes volumeID the series' match, in place of any it has. Nothing
// changes unless ComicVine answers, or answered before, and the volume has at least
// one of the comics' issues.
func (w *Worker) Pick(seriesID string, volumeID int) error {
	if _, err := w.Store.GetSeries(seriesID); err != nil {
		return err
	}
	vd, vines, err := w.fetch(volumeID)
	if err != nil {
		return err
	}
	w.writes.Lock()
	defer w.writes.Unlock()
	b, err := w.binderFor(seriesID, vd.Name, vines)
	if err != nil {
		return err
	}
	if b.hasNone() {
		return ErrNoneOfThem
	}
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

// Hold keeps the worker from writing until done is called.
func (w *Worker) Hold() (done func()) {
	w.writes.Lock()
	return w.writes.Unlock
}

// Volume is a volume with its issues, for a person.
func (w *Worker) Volume(id int) (*comicvine.VolumeDetail, []comicvine.Issue, error) {
	return w.fetch(id)
}

// DetailsOf is what a comic gets that is this issue, one of volume's.
func (w *Worker) DetailsOf(volume string, issues []comicvine.Issue, id int) (store.IssueEnrichment, error) {
	at := slices.IndexFunc(issues, func(i comicvine.Issue) bool { return i.ID == id })
	if at < 0 {
		return store.IssueEnrichment{}, store.ErrNotFound
	}
	creators, err := w.knownPeople(id)
	i := issues[at]
	if len(issues) == 1 { // a book, which is called what its volume is
		i.Title = volume
	}
	return store.IssueEnrichment{VineID: id, Title: i.Title, Summary: i.Summary, CoverDate: i.CoverDate, Creators: creators}, err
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

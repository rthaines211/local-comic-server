package admin

import (
	"strconv"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/store"
)

// looksAt is how many of a series' choices get what is read for each: the first ones
// are what people look at.
const looksAt = 12

// descriptionLength is about two lines beside a cover.
const descriptionLength = 200

// fitsTime is how long an answer waits for lists to be read. A long Inbox has hundreds,
// and the rest of them is there the next time.
const fitsTime = time.Second

// savedNumbers is the numbers of a volume's issues as ComicVine last gave them, nil when
// they aren't at hand. After until it reads no more.
func (a *Admin) savedNumbers(volume int, until time.Time) []string {
	a.numbersMu.Lock()
	defer a.numbersMu.Unlock()
	if n, ok := a.numbers[volume]; ok && time.Since(n.read) < time.Hour {
		return n.list
	}
	if time.Now().After(until) {
		return nil
	}
	var list []string
	for _, i := range a.Vine.Client.SavedIssues(volume) {
		list = append(list, i.Number)
	}
	if list != nil {
		if a.numbers == nil || len(a.numbers) > 5000 {
			a.numbers = map[int]numbersOf{}
		}
		a.numbers[volume] = numbersOf{time.Now(), list}
	}
	return list
}

type numbersOf struct {
	read time.Time
	list []string
}

// tell says of each choice how many of the series' comics it fits, and what it is
// about. It asks ComicVine nothing. s is nil when it isn't known who they are for.
func (a *Admin) tell(s *store.Series, issues []store.Issue, hits []VolumeHit, until time.Time) {
	for n := range hits[:min(len(hits), looksAt)] {
		h := &hits[n]
		m := a.matcher()
		if h.Description == "" && m != nil && !h.Online {
			if v, err := m.LookupVolume(h.Source, h.VolumeID); err == nil {
				h.Description = enrichment.Snippet(comicvine.StripHTML(v.Description), descriptionLength)
			}
		}
		if s == nil {
			continue
		}
		var numbers []string
		if m != nil && !h.Online {
			numbers, _ = m.NumbersIn(h.Source, h.VolumeID)
		} else if a.Vine != nil && h.Source == store.SourceComicVine {
			id, _ := strconv.Atoi(h.VolumeID)
			numbers = a.savedNumbers(id, until)
		}
		if len(numbers) > 0 {
			h.Fits, h.Of = enrichment.Fitting(s, issues, h.Name, numbers)
		}
	}
}

// tellFor is tell for a series of the library.
func (a *Admin) tellFor(seriesID string, hits []VolumeHit, until time.Time) {
	var issues []store.Issue
	s, err := a.Store.GetSeries(seriesID)
	if err != nil {
		s = nil
	} else if issues, err = a.Store.ListIssues(seriesID); err != nil {
		s = nil
	}
	a.tell(s, issues, hits, until)
}

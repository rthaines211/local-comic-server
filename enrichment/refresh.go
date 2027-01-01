package enrichment

import (
	"cmp"
	"log"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// refreshOne looks up one matched series that got a new comic or still comes out,
// and fills in the issues that have no details. In one that still comes out it
// takes over what ComicVine has added to the others as well. It returns true when
// it did work, like processOne.
func (w *Worker) refreshOne(nowMs int64) (bool, error) {
	now := time.UnixMilli(nowMs)
	r, err := w.Store.NextMatchRefresh(now)
	if r == nil || err != nil {
		return false, err
	}
	if w.room(comicvine.Lists) != nil {
		return false, nil
	}
	vines, err := w.Client.RefreshVolumeIssues(r.VolumeID)
	if w.note(err) != nil {
		if spent(err) {
			return false, nil
		}
		if comicvine.Outage(err) {
			return false, err // still due
		}
		if serr := w.Store.MatchRefreshed(r, true, false, now); serr != nil {
			return false, serr
		}
		return true, err
	}

	w.writes.Lock()
	defer w.writes.Unlock()
	// A person may have changed the match while ComicVine was asked.
	st, err := w.Store.GetEnrichmentState(r.SeriesID)
	if err != nil || st.Status != "enriched" {
		return true, ignoreGone(err)
	}
	e, err := w.Store.GetSeriesEnrichment(r.SeriesID)
	if err != nil || e.VolumeID != r.VolumeID {
		return true, ignoreGone(err)
	}
	running := comicvine.Running(vines, now)
	filled, missing, err := w.saveIssues(r.SeriesID, e.VolumeName, vines, !running)
	if err != nil {
		return false, err
	}
	if err := w.Store.MatchRefreshed(r, missing > 0, running, now); err != nil {
		return false, err
	}
	if len(filled) > 0 {
		w.toFiles(filled)
		return true, w.Store.TouchSeries(r.SeriesID)
	}
	return true, nil
}

// toFiles has the details of comics written into their files, where that is turned
// on. The match is saved already, so a failure here is no failure of it.
func (w *Worker) toFiles(issueIDs []string) {
	if err := w.Store.EnqueueWriteback(issueIDs...); err != nil {
		log.Printf("enrichment: writeback enqueue: %v", err)
	}
}

func ignoreGone(err error) error {
	if err == store.ErrNotFound {
		return nil
	}
	return err
}

// saveIssues gives a series' issues the details of the volume's issues with
// the same number; onlyNew leaves those alone that ComicVine already filled, and
// filled is the ones that changed. A comic that has its ComicVine number in
// it is that issue, unless its own number says otherwise. missing counts the
// numbered issues the volume doesn't have. What a person typed stays
// (store.UpsertIssueEnrichment), and what ComicVine doesn't say any more too.
// Callers hold w.writes.
func (w *Worker) saveIssues(seriesID, volumeName string, vines []comicvine.Issue, onlyNew bool) (filled []string, missing int, err error) {
	b, err := w.binderFor(seriesID, volumeName, vines)
	if err != nil {
		return nil, 0, err
	}
	have, err := w.Store.ListIssueEnrichmentForSeries(seriesID)
	if err != nil {
		return nil, 0, err
	}

	picked, err := w.Store.PickedIssues(seriesID)
	if err != nil {
		return nil, 0, err
	}

	now := time.Now().UnixMilli()
	for _, i := range b.issues {
		if picked[i.ID] {
			continue
		}
		was := have[i.ID]
		if onlyNew && was.VineID != 0 {
			continue
		}
		vi, ok, lacks := b.issueOf(i)
		if lacks {
			missing++
		}
		if !ok {
			continue
		}
		title, summary, date, creators := vi.Title, vi.Summary, vi.CoverDate, ""
		if was.VineID == vi.ID || was.VineID == 0 { // 0: Metron filled it in
			title, summary, date = cmp.Or(title, was.Title), cmp.Or(summary, was.Summary), cmp.Or(date, was.CoverDate)
			if was.VineID == vi.ID && title == was.Title && summary == was.Summary && date == was.CoverDate {
				continue
			}
			creators = was.Creators
		}
		if creators == "" {
			if creators, err = w.knownPeople(vi.ID); err != nil {
				return filled, missing, err
			}
		}
		if err := w.Store.UpsertIssueEnrichment(store.IssueEnrichment{
			IssueID:    i.ID,
			VineID:     vi.ID,
			Title:      title,
			Summary:    summary,
			CoverDate:  date,
			PageCount:  was.PageCount,
			Characters: was.Characters,
			Creators:   creators,
			EnrichedAt: now,
		}); err != nil {
			return filled, missing, err
		}
		filled = append(filled, i.ID)
	}
	return filled, missing, nil
}

// binder tells which issue of a volume each comic of a series is.
type binder struct {
	issues   []store.Issue
	volume   string
	count    int
	byNumber map[string]comicvine.Issue
	byID     map[int]comicvine.Issue
	kinds    kinds
	tags     map[string]store.VineTag
	singles  bool           // it is a series of single issues, not of books
	years    map[string]int // when each came out, by its name or details
	clashing map[string]bool
}

func (w *Worker) binderFor(seriesID, volumeName string, vines []comicvine.Issue) (*binder, error) {
	b := &binder{volume: volumeName, count: len(vines), byNumber: make(map[string]comicvine.Issue, len(vines)), byID: make(map[int]comicvine.Issue, len(vines))}
	for _, vi := range vines {
		b.byID[vi.ID] = vi
		b.byNumber[NormalizeIssueNumber(vi.Number)] = vi
	}
	series, err := w.Store.GetSeries(seriesID)
	if err != nil {
		return nil, err
	}
	if b.issues, err = w.Store.ListIssues(seriesID); err != nil {
		return nil, err
	}
	b.kinds = kindsOf(series, b.issues)
	b.singles = singleIssues(volumeName, vines)
	if b.years, err = fileYears(w.Store, seriesID); err != nil {
		return nil, err
	}
	b.clashing = clashing(series, b.issues, b.years)
	b.tags, err = w.Store.ListVineTags(seriesID)
	return b, err
}

// issueOf is the volume's issue that a comic is. lacks is true when the volume has
// none of the comic's number, and not when the comic says nothing about that: it has
// no number, or is an annual beside the issues.
func (b *binder) issueOf(i store.Issue) (vi comicvine.Issue, ok, lacks bool) {
	number := NormalizeIssueNumber(i.Number)
	vi, ok = b.byID[b.tags[i.ID].Issue]
	if ok && (number == "" || number == NormalizeIssueNumber(vi.Number) || parse.WithoutVariant(number) == NormalizeIssueNumber(vi.Number)) {
		return vi, true, false
	}
	if number == "" || !b.kinds.inVolume(i.ID, b.volume) {
		return vi, false, false
	}
	if b.kinds.of[i.ID] == book && b.singles {
		return vi, false, false // Vol. 2 isn't issue 2
	}
	vi, ok = parse.ByNumber(b.byNumber, number)
	if ok && b.clashing[i.ID] && !near(b.years[i.ID], yearOf(vi.CoverDate)) {
		return comicvine.Issue{}, false, false // it's the other series' issue of that number
	}
	return vi, ok, !ok
}

// hasNone is whether the volume has none of the series' issues, so that it can't be
// the right one. A book is often the only issue of a volume of its own, whatever
// number it has here.
func (b *binder) hasNone() bool {
	if b.count == 0 || b.count == 1 && (len(b.issues) == 1 || b.kinds.count[book] == len(b.issues)) {
		return false
	}
	lacked := false
	for _, i := range b.issues {
		_, ok, lacks := b.issueOf(i)
		if ok {
			return false
		}
		lacked = lacked || lacks
	}
	return lacked
}

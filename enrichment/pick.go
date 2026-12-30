package enrichment

import (
	"sort"
	"strings"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// What a person decides about a match. None of it touches a comic file or
// reading progress: a match is only what the store says about a series.

// searchSize is how many volumes a person's search asks for.
const searchSize = 30

// Search looks volumes up for a person. With a series the likeliest come first,
// by the same scoring automatic matching uses; without one (nil) they stay in
// ComicVine's order.
func (w *Worker) Search(query string, series *store.Series) ([]Candidate, error) {
	if w.Client.Available() < 1 {
		return nil, comicvine.ErrLimit
	}
	vols, err := w.Client.FindVolumes(query, searchSize)
	if w.note(err) != nil {
		return nil, err
	}
	if series != nil {
		sort.SliceStable(vols, func(i, j int) bool {
			return score(query, series.Year, series.IssueCount, vols[i]) > score(query, series.Year, series.IssueCount, vols[j])
		})
	}
	out := make([]Candidate, 0, len(vols))
	for _, v := range vols {
		out = append(out, NewCandidate(v))
	}
	return out, nil
}

// SearchName is the words to look a series up by: its name without the year
// and other brackets, which ComicVine's search takes literally.
func SearchName(name string) string {
	return strings.TrimSpace(spaceRe.ReplaceAllString(parenRe.ReplaceAllString(name, " "), " "))
}

// Pick makes volumeID the series' match, in place of any it has. Nothing
// changes unless ComicVine answers.
func (w *Worker) Pick(seriesID string, volumeID int) error {
	if _, err := w.Store.GetSeries(seriesID); err != nil {
		return err
	}
	if w.Client.Available() < 2 {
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

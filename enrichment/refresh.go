package enrichment

import (
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// refreshOne looks up one matched series that got a new comic, and fills in
// the issues that have no details. What the series and its other issues have
// stays as it is. It returns true when it did work, like processOne.
func (w *Worker) refreshOne(nowMs int64) (bool, error) {
	now := time.UnixMilli(nowMs)
	r, err := w.Store.NextMatchRefresh(now)
	if r == nil || err != nil {
		return false, err
	}
	if w.Client.Available() < peopleReserve {
		return false, nil
	}
	vines, err := w.Client.RefreshVolumeIssues(r.VolumeID)
	if w.note(err) != nil {
		if comicvine.Outage(err) {
			return false, err // still due
		}
		if serr := w.Store.MatchRefreshed(r, true, now); serr != nil {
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
	filled, missing, err := w.saveIssues(r.SeriesID, e.VolumeName, vines, true)
	if err != nil {
		return false, err
	}
	if err := w.Store.MatchRefreshed(r, missing > 0, now); err != nil {
		return false, err
	}
	if filled > 0 {
		return true, w.Store.TouchSeries(r.SeriesID)
	}
	return true, nil
}

func ignoreGone(err error) error {
	if err == store.ErrNotFound {
		return nil
	}
	return err
}

// saveIssues gives a series' issues the details of the volume's issues with
// the same number; onlyNew leaves those alone that ComicVine already filled.
// missing counts the numbered issues the volume doesn't have. What a person
// typed stays (store.UpsertIssueEnrichment). Callers hold w.writes.
func (w *Worker) saveIssues(seriesID, volumeName string, vines []comicvine.Issue, onlyNew bool) (filled, missing int, err error) {
	byNumber := make(map[string]comicvine.Issue, len(vines))
	for _, vi := range vines {
		byNumber[NormalizeIssueNumber(vi.Number)] = vi
	}
	issues, err := w.Store.ListIssues(seriesID)
	if err != nil {
		return 0, 0, err
	}
	have, err := w.Store.ListIssueEnrichmentForSeries(seriesID)
	if err != nil {
		return 0, 0, err
	}
	// Annual 1 in the series' own folder isn't its issue 1.
	annuals := 0
	for _, i := range issues {
		if isAnnual(i) {
			annuals++
		}
	}
	// Nor is a collected edition among single issues: "Saga v01" is no issue 1.
	books := 0
	folder := ""
	if s, err := w.Store.GetSeries(seriesID); err == nil {
		folder = s.FolderPath
	}
	for _, i := range issues {
		if isBook(folder, i) {
			books++
		}
	}
	skipBooks := books < len(issues)
	skipAnnuals := annuals < len(issues) && !strings.Contains(strings.ToLower(volumeName), "annual")

	now := time.Now().UnixMilli()
	for _, i := range issues {
		number := NormalizeIssueNumber(i.Number)
		if number == "" || skipAnnuals && isAnnual(i) || skipBooks && isBook(folder, i) || onlyNew && have[i.ID].VineID != 0 {
			continue
		}
		vi, ok := byNumber[number]
		if !ok {
			missing++
			continue
		}
		if err := w.Store.UpsertIssueEnrichment(store.IssueEnrichment{
			IssueID:    i.ID,
			VineID:     vi.ID,
			Title:      vi.Title,
			Summary:    vi.Summary,
			CoverDate:  vi.CoverDate,
			EnrichedAt: now,
		}); err != nil {
			return filled, missing, err
		}
		filled++
	}
	return filled, missing, nil
}

// isBook reports whether a comic of the series in folder is a collected edition.
func isBook(folder string, i store.Issue) bool {
	return store.BookFormat(folder) != "" || parse.ParseFile(i.Filename).IsCollection
}

func isAnnual(i store.Issue) bool {
	if i.Format != "" {
		return i.Format == "annual"
	}
	return parse.ParseFile(i.Filename).Format == "annual"
}

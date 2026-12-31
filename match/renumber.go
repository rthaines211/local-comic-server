package match

import (
	"context"
	"errors"
	"slices"

	"github.com/rthaines211/gutter-server/store"
)

// Renumbered ties a comic whose number someone changed to the issue that now has
// it, and in a confirmed series gives it that issue's details. An issue a person
// tied it to by hand stays. ours is false when the data file doesn't decide about
// the series.
func (r *Runner) Renumbered(ctx context.Context, seriesID, issueID string) (ours bool, err error) {
	m, err := r.st.GetSeriesMatch(seriesID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if m.VolumeID == "" || m.DontMatch {
		return m.State == store.MatchStateConfirmed || m.DontMatch, nil
	}
	matches, err := r.st.ListIssueMatchesForSeries(seriesID)
	if err != nil {
		return true, err
	}
	at := slices.IndexFunc(matches, func(im store.IssueMatch) bool { return im.IssueID == issueID })
	if at >= 0 && matches[at].Method == MethodHumanRepin {
		return true, nil
	}
	s, err := r.st.GetSeries(seriesID)
	if err != nil {
		return true, err
	}
	if m.State == store.MatchStateConfirmed {
		if err := r.st.DropIssueMatch(issueID); err != nil {
			return true, err
		}
		_, err = r.fillAndApply(ctx, *s)
		return true, err
	}
	// Only a guess so far, so there are no details, but a yes would give it the old
	// number's. What the first page says counts more than the number.
	if at < 0 || matches[at].Method == MethodVolumeNumber {
		if err := r.st.DropIssueMatch(issueID); err != nil {
			return false, err
		}
		if m.Method == MethodHumanVolume {
			_, _, err = r.matchSeries(ctx, *s, m.Source, m.VolumeID)
		} else {
			_, _, err = r.matchSeries(ctx, *s, "", "")
		}
	}
	return false, err
}

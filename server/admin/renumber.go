package admin

import (
	"context"

	"github.com/rthaines211/gutter-server/match"
)

// Renumbered gives a comic whose number someone changed the details of the issue
// that now has it, when its series is matched.
func (a *Admin) Renumbered(ctx context.Context, seriesID, issueID string) error {
	if a.matcher() != nil {
		defer a.matcher().Decide()()
		ours, err := a.matcher().Renumbered(ctx, seriesID, issueID)
		if err == match.ErrOffline {
			err = nil // it gets them with the next run
		}
		if ours || err != nil {
			return err
		}
	}
	if a.Vine != nil {
		return a.Vine.Renumbered(seriesID, issueID)
	}
	return nil
}

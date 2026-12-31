package organize

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/rthaines211/gutter-server/moves"
	"github.com/rthaines211/gutter-server/store"
)

// Report summarizes an Apply run.
type Report struct {
	Applied int
	Skipped int      // conflicts/flags encountered at apply time
	Errors  []string // one line per skipped/failed op: "old -> new: reason"
}

func recordSkip(report *Report, op Op, reason string) {
	report.Skipped++
	report.Errors = append(report.Errors, fmt.Sprintf("%s -> %s: %s", op.Old, op.New, reason))
}

// filterOps flattens a Plan to the ops of one kind, optionally restricted to
// one series (seriesID == "" means everything).
func filterOps(p *Plan, kind OpKind, seriesID string) []Op {
	var out []Op
	for _, sp := range p.Series {
		for _, op := range sp.Ops {
			if op.Kind != kind {
				continue
			}
			if seriesID != "" && op.SeriesID != seriesID {
				continue
			}
			out = append(out, op)
		}
	}
	return out
}

// Apply executes the current plan. seriesID == "" applies everything;
// otherwise only ops whose SeriesID matches (after each phase the id is
// re-derived, since a folder rename changes the slug).
//
// Apply re-plans before each of its three phases (folder renames, moves,
// file renames) because earlier phases change series IDs and folder names
// that later ops reference — the plan captured before phase 1 is stale by
// the time phase 2 runs.
func (o *Organizer) Apply(seriesID string) (Report, error) {
	var report Report

	// Unmount protection: every configured root must be reachable, or we do
	// zero work. Same idea as match.Runner.libraryGone.
	for _, root := range o.Roots {
		if store.RootOffline(root) {
			return Report{}, fmt.Errorf("library root offline: %s", root)
		}
		if _, err := os.Stat(root); err != nil {
			return Report{}, fmt.Errorf("library root missing: %s", root)
		}
	}

	if o.batch == nil {
		what := o.What
		if what == "" {
			what = "Organize: all series"
			if s, err := o.St.GetSeries(seriesID); err == nil {
				what = "Organize: " + s.Name
			}
		}
		o.batch = moves.Start(o.St, o.Roots, o.CoverDir, what)
	}

	// --- Phase 1: folder renames (plus the one-time flag accounting). ---
	plan1, err := o.Plan()
	if err != nil {
		return report, err
	}
	// Flags are stable planning facts (bad match data, sanitize failures,
	// duplicate targets) independent of what the other phases do, so they're
	// counted once here rather than once per phase.
	for _, op := range filterOps(plan1, OpFlag, seriesID) {
		recordSkip(&report, op, op.Reason)
	}
	// A folder inside another first: its series' id changes with the outer one.
	folders := filterOps(plan1, OpRenameFolder, seriesID)
	slices.SortStableFunc(folders, func(a, b Op) int { return len(b.in) - len(a.in) })
	for _, op := range folders {
		id, _, err := o.batch.Folder(op.SeriesID, op.New)
		if err := settle(&report, op, err); err != nil {
			return report, err
		}
		if err == nil && op.SeriesID == seriesID {
			seriesID = id
		}
	}

	// --- Phase 2: moves, against a fresh plan reflecting phase 1's renames. ---
	plan2, err := o.Plan()
	if err != nil {
		return report, err
	}
	for _, op := range filterOps(plan2, OpMoveFile, seriesID) {
		_, err := o.batch.ToSeries(op.IssueID, op.Target)
		if err := settle(&report, op, err); err != nil {
			return report, err
		}
	}

	// --- Phase 3: file renames, against a fresh plan again. ---
	plan3, err := o.Plan()
	if err != nil {
		return report, err
	}
	for _, op := range filterOps(plan3, OpRenameFile, seriesID) {
		_, err := o.batch.Comic(op.IssueID, op.New)
		if err := settle(&report, op, err); err != nil {
			return report, err
		}
	}

	return report, nil
}

// settle notes how one op went. An error that isn't about this op alone (the
// database can't be read) is returned to end Apply.
func settle(report *Report, op Op, err error) error {
	var no moves.Refusal
	var disk *os.LinkError
	switch {
	case err == nil:
		report.Applied++
	case errors.As(err, &no), errors.As(err, &disk), errors.Is(err, store.ErrNotFound):
		recordSkip(report, op, err.Error())
	default:
		recordSkip(report, op, err.Error())
		return err
	}
	return nil
}

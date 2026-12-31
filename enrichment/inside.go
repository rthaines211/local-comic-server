package enrichment

import (
	"encoding/json"

	"github.com/rthaines211/gutter-server/comicvine"
)

const (
	// choicesInside is how many of a series' choices get their list of issues.
	choicesInside = 3
	// listsReserve is how many of the hour's questions about lists stay for matches.
	listsReserve = 100
)

// lookInside gets the list of issues of a volume that a series in the Inbox could be,
// so that a person sees how many of their comics it fits before they pick it. One at a
// time, and each once: the answer is kept on disk. It returns true when it did work.
func (w *Worker) lookInside() (bool, error) {
	if w.FromFile != nil && w.FromFile() || w.Client.Available(comicvine.Lists) < listsReserve {
		return false, nil
	}
	waiting, err := w.Store.ListPendingReview()
	if err != nil {
		return false, err
	}
	for _, st := range waiting {
		var cands []Candidate
		if json.Unmarshal([]byte(st.Candidates), &cands) != nil || len(cands) < 2 {
			continue
		}
		for _, c := range cands[:min(len(cands), choicesInside)] {
			if w.inside[c.VolumeID] {
				continue
			}
			if w.inside == nil {
				w.inside = map[int]bool{}
			}
			if w.Client.SavedIssues(c.VolumeID) != nil {
				w.inside[c.VolumeID] = true
				continue
			}
			_, err := w.Client.ListVolumeIssues(c.VolumeID)
			if spent(err) {
				return false, nil
			}
			if w.note(err); comicvine.Outage(err) {
				return false, err
			}
			w.inside[c.VolumeID] = true
			return true, nil
		}
	}
	return false, nil
}

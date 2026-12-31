package enrichment

// Renumbered gives a comic whose number someone changed the details of the issue
// that now has it. What they typed stays. The ones of the old number go even when
// the new can't be had just now: then the worker gets them.
func (w *Worker) Renumbered(seriesID, issueID string) error {
	e, err := w.Store.GetSeriesEnrichment(seriesID)
	if err == nil && e.VolumeID == 0 && e.Status == "auto" { // a folder of separate books
		if err := w.Store.ClearIssueMatchDetails(issueID); err != nil {
			return err
		}
		w.Kick()
		return w.Store.RefreshSoon(seriesID)
	}
	if err != nil || e.VolumeID == 0 {
		return ignoreGone(err)
	}
	vines, verr := w.Client.ListVolumeIssues(e.VolumeID) // on disk since the match
	w.writes.Lock()
	defer w.writes.Unlock()
	now, err := w.Store.GetSeriesEnrichment(seriesID)
	if err != nil || now.VolumeID != e.VolumeID {
		return ignoreGone(err)
	}
	if err := w.Store.ClearIssueMatchDetails(issueID); err != nil {
		return err
	}
	missing := 0
	if verr == nil {
		if _, missing, err = w.saveIssues(seriesID, e.VolumeName, vines, true); err != nil {
			return err
		}
	}
	if verr != nil || missing > 0 {
		if err := w.Store.RefreshSoon(seriesID); err != nil {
			return err
		}
		w.Kick()
	}
	return nil
}

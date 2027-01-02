package enrichment

import (
	"cmp"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/metron"
	"github.com/rthaines211/gutter-server/store"
)

// MetronClient is what the worker asks Metron, which knows the ComicVine number of its
// series; faked in tests.
type MetronClient interface {
	SeriesByCVID(cvID int) (*metron.Series, error)
	ListSeriesIssues(seriesID int) ([]metron.IssueResult, error)
	GetIssue(id int) (*metron.Issue, error)
}

const (
	// metronAtOnce is how many issues are asked about before the worker looks whether
	// something more pressing came in. Each takes a few seconds.
	metronAtOnce = 5
	// metronAgain is when Metron is asked once more about what it didn't know.
	metronAgain = 7 * 24 * time.Hour
	// metronRest is how long it's left alone after it didn't answer.
	metronRest = time.Hour
)

// gaps is what Metron had nothing about, so that it isn't asked at every look.
type gaps struct {
	volumes  map[int]time.Time
	issues   map[string]time.Time
	notUntil time.Time
}

// askMetron fills in issues of matched series that ComicVine doesn't have or says
// nothing about. It writes only where nothing is. It returns true when it did work, like
// processOne. A matching data file asks Metron itself.
func (w *Worker) askMetron(now time.Time) (bool, error) {
	if w.Metron == nil || w.FromFile != nil && w.FromFile() || now.Before(w.gaps.notUntil) {
		return false, nil
	}
	blank, err := w.Store.ListBlankIssues()
	if err != nil {
		return false, err
	}
	if w.gaps.issues == nil {
		w.gaps.issues, w.gaps.volumes = map[string]time.Time{}, map[int]time.Time{}
	}
	for _, s := range blank {
		if now.Sub(w.gaps.volumes[s.VolumeID]) < metronAgain {
			continue
		}
		var todo []string
		for _, id := range s.Issues {
			if now.Sub(w.gaps.issues[id]) >= metronAgain {
				todo = append(todo, id)
			}
		}
		if len(todo) == 0 {
			continue
		}
		err := w.fillFromMetron(s, todo[:min(len(todo), metronAtOnce)], now)
		switch {
		case errors.Is(err, metron.ErrNotFound):
			w.gaps.volumes[s.VolumeID] = now
		case metron.Outage(err):
			log.Printf("enrichment: %v", err)
			w.gaps.notUntil = now.Add(metronRest)
			return false, nil // ComicVine can still be asked
		case err != nil:
			log.Printf("enrichment: %s: %v", s.SeriesID, err)
			w.gaps.volumes[s.VolumeID] = now
		}
		return true, nil
	}
	return false, nil
}

// fillFromMetron does it for a few issues of one series.
func (w *Worker) fillFromMetron(s store.BlankIssues, ids []string, now time.Time) error {
	series, err := w.Metron.SeriesByCVID(s.VolumeID)
	if err != nil {
		return err
	}
	list, err := w.Metron.ListSeriesIssues(series.ID)
	if err != nil {
		return err
	}
	theirs := make([]comicvine.Issue, 0, len(list))
	for _, i := range list {
		theirs = append(theirs, comicvine.Issue{ID: i.ID, Number: i.Number, CoverDate: i.CoverDate})
	}
	b, err := w.binderFor(s.SeriesID, series.Name, theirs)
	if err != nil {
		return ignoreGone(err)
	}
	b.byID = nil // the numbers in the comics are ComicVine's, and these are Metron's
	issues := map[string]store.Issue{}
	for _, i := range b.issues {
		issues[i.ID] = i
	}
	var filled []string
	for _, id := range ids {
		select {
		case <-w.stop:
			return nil
		default:
		}
		w.gaps.issues[id] = now
		i, here := issues[id]
		if !here {
			continue
		}
		which, ok, _ := b.issueOf(i)
		if !ok {
			continue
		}
		found, err := w.Metron.GetIssue(which.ID)
		if metron.Outage(err) {
			delete(w.gaps.issues, id)
			if ferr := w.filled(s.SeriesID, filled); ferr != nil {
				return ferr
			}
			return err
		}
		if err != nil {
			log.Printf("enrichment: %s: %v", id, err)
			continue
		}
		if tag := b.tags[id].Issue; tag != 0 && found.CVID != 0 && tag != found.CVID {
			continue // the comic says it's another
		}
		did, err := w.saveFromMetron(s, id, found, now)
		if err != nil {
			return err
		}
		if did {
			filled = append(filled, id)
		}
	}
	return w.filled(s.SeriesID, filled)
}

func (w *Worker) filled(seriesID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	w.toFiles(ids)
	return w.Store.TouchSeries(seriesID)
}

// saveFromMetron puts an issue's details where there are none.
func (w *Worker) saveFromMetron(s store.BlankIssues, id string, i *metron.Issue, now time.Time) (bool, error) {
	w.writes.Lock()
	defer w.writes.Unlock()
	// A person may have changed the match while Metron was asked.
	st, err := w.Store.GetEnrichmentState(s.SeriesID)
	if err != nil || st.Status != "enriched" {
		return false, ignoreGone(err)
	}
	e, err := w.Store.GetSeriesEnrichment(s.SeriesID)
	if err != nil || e.VolumeID != s.VolumeID {
		return false, ignoreGone(err)
	}
	have, err := w.Store.ListIssueEnrichmentForSeries(s.SeriesID)
	if err != nil {
		return false, err
	}
	was := have[id]
	if was.Title != "" || was.Summary != "" || was.VineID != 0 && i.CVID != 0 && was.VineID != i.CVID {
		return false, nil
	}
	is := was
	is.IssueID, is.EnrichedAt = id, now.UnixMilli()
	is.VineID = cmp.Or(was.VineID, i.CVID)
	is.Title, is.Summary = i.Title, strings.TrimSpace(i.Desc)
	is.CoverDate = cmp.Or(was.CoverDate, i.CoverDate)
	if was.Creators == "" || was.Creators == "[]" {
		people := []store.Creator{}
		for _, c := range i.Credits {
			if c.Creator != "" && len(c.Roles) > 0 {
				people = append(people, store.Creator{Name: c.Creator, Role: strings.Join(c.Roles, ", ")})
			}
		}
		if len(people) > 0 {
			b, err := json.Marshal(people)
			if err != nil {
				return false, err
			}
			is.Creators = string(b)
		}
	}
	if is.Title == "" && is.Summary == "" && is.CoverDate == was.CoverDate && is.Creators == was.Creators {
		return false, nil
	}
	if err := w.Store.UpsertIssueEnrichment(is); err != nil {
		return false, err
	}
	return true, nil
}

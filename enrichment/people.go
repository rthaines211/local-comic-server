package enrichment

import (
	"encoding/json"
	"errors"
	"log"
	"maps"
	"slices"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

// ComicVine's list of a volume's issues doesn't say who made each, or which story it
// is part of. That takes a question for every issue, so it's the last thing the
// worker does, and what someone opens is asked for at once.

const (
	// issuesAtOnce is how many issues are asked about before the worker looks
	// whether something more pressing came in.
	issuesAtOnce = 10
	// issuesReserve is how many of the hour's questions about single issues are left
	// for the ones people open, and for telling series by the numbers in their files.
	issuesReserve = 60
)

// askAboutIssues asks who made the library's issues and which stories they are part
// of, a few at a time. It returns true when it did work, like processOne.
func (w *Worker) askAboutIssues() (bool, error) {
	if w.FromFile != nil && w.FromFile() || w.Client.Available(comicvine.Lookups) < issuesReserve {
		return false, nil
	}
	ids, err := w.Store.ListVineIssuesToAsk(time.Now(), issuesAtOnce)
	if err != nil || len(ids) == 0 {
		return false, err
	}
	stories := false
	changed := map[string]bool{}
	for _, id := range ids {
		select {
		case <-w.stop:
			return false, nil
		default:
		}
		v, comics, aerr := w.askIssue(id)
		if comicvine.Outage(aerr) {
			err = aerr
			break
		}
		if aerr != nil {
			return false, aerr
		}
		stories = stories || len(v.Arcs) > 0
		for _, c := range comics {
			changed[c] = true
		}
	}
	if cerr := w.creditSeriesOf(changed); cerr != nil {
		return false, cerr
	}
	if stories && w.Stories != nil {
		w.Stories()
	}
	if spent(err) {
		return false, nil
	}
	return err == nil, err
}

// askIssue asks ComicVine about one issue and keeps the answer. An issue it doesn't
// know is kept as one with nobody named, so that it isn't asked about again and again.
// comics is those whose people changed.
func (w *Worker) askIssue(id int64) (v store.VineIssue, comics []string, err error) {
	v = store.VineIssue{ID: id, FetchedAt: time.Now().UnixMilli()}
	d, err := w.Client.GetIssue(int(id))
	if comicvine.Outage(err) {
		if !spent(err) {
			w.note(err)
		}
		return v, nil, err
	}
	w.note(nil)
	if err != nil {
		log.Printf("enrichment: issue %d: %v", id, err)
	} else {
		for _, c := range d.Creators {
			v.Creators = append(v.Creators, store.Creator{ID: c.ID, Name: c.Name, Role: c.Role})
		}
		for _, a := range d.Arcs {
			v.Arcs = append(v.Arcs, store.VineArc{ID: a.ID, Name: a.Name})
		}
	}
	comics, err = w.Store.SaveVineIssue(v)
	if err == nil {
		w.toFiles(comics)
	}
	return v, comics, err
}

// People is who made an issue, by ComicVine's number of it: as it said before, or
// else as it says now.
func (w *Worker) People(id int64) ([]store.Creator, error) {
	v, err := w.Store.GetVineIssue(id)
	if err == nil {
		return v.Creators, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	asked, comics, err := w.askIssue(id)
	if err != nil {
		return nil, err
	}
	changed := map[string]bool{}
	for _, c := range comics {
		changed[c] = true
	}
	if err := w.creditSeriesOf(changed); err != nil {
		log.Printf("enrichment: %v", err) // the issue's own are saved
	}
	if len(asked.Arcs) > 0 && w.Stories != nil {
		w.Stories()
	}
	return asked.Creators, nil
}

// knownPeople is who made an issue as far as that was asked, as it's stored: "" when
// it wasn't.
func (w *Worker) knownPeople(id int) (string, error) {
	v, err := w.Store.GetVineIssue(int64(id))
	if errors.Is(err, store.ErrNotFound) || err == nil && len(v.Creators) == 0 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(v.Creators)
	return string(b), err
}

func (w *Worker) creditSeriesOf(comics map[string]bool) error {
	series := map[string]bool{}
	for c := range comics {
		id, err := w.Store.SeriesIDForComic(c)
		if err != nil {
			continue // it's gone meanwhile
		}
		series[id] = true
	}
	w.writes.Lock()
	defer w.writes.Unlock()
	for id := range series {
		changed, err := w.creditSeries(id)
		if err == nil && changed {
			err = w.Store.TouchSeries(id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// creditSeries gives a series the people of its issues when ComicVine names those of
// the whole volume without saying what they did. Without that LCS can't tell the
// writer. What someone typed stays. Callers hold w.writes.
func (w *Worker) creditSeries(seriesID string) (changed bool, err error) {
	e, err := w.Store.GetSeriesEnrichment(seriesID)
	if err != nil || e.VolumeID == 0 || e.Status == "manual" {
		return false, ignoreGone(err)
	}
	if w.FromFile != nil && w.FromFile() {
		return false, nil
	}
	issues, err := w.Store.ListIssueEnrichmentForSeries(seriesID)
	if err != nil {
		return false, err
	}
	var lists [][]store.Creator
	for _, id := range slices.Sorted(maps.Keys(issues)) {
		i := issues[id]
		var list []store.Creator
		if json.Unmarshal([]byte(i.Creators), &list) == nil && len(list) > 0 {
			lists = append(lists, list)
		}
	}
	if len(lists) == 0 {
		return false, nil
	}
	// It was asked for when the series was matched, so this is from disk.
	if vd, err := w.Client.GetVolume(e.VolumeID); err != nil || slices.ContainsFunc(vd.Creators, func(c comicvine.Creator) bool { return c.Role != "" }) {
		return false, nil
	}
	b, err := json.Marshal(store.Everyone(lists))
	if err != nil {
		return false, err
	}
	was := e.Creators
	e.Creators = string(b)
	if err := w.Store.UpsertSeriesEnrichment(*e); err != nil {
		return false, err
	}
	now, err := w.Store.GetSeriesEnrichment(seriesID)
	return err == nil && now.Creators != was, err
}

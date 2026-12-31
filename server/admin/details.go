package admin

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/store"
)

// MatchInfo is what the match of a series says beyond its details.
type MatchInfo struct {
	Source   string `json:"source,omitempty"`
	VolumeID string `json:"volume_id,omitempty"`
	URL      string `json:"url,omitempty"`     // the page about it
	Missing  []int  `json:"missing,omitempty"` // issues between the ones someone has
}

// volumeOf is the volume a series has its details from, "" for none.
func (a *Admin) volumeOf(seriesID string) (source, volumeID string, err error) {
	m, err := a.Store.GetSeriesMatch(seriesID)
	if err == nil && m.State == store.MatchStateConfirmed && m.VolumeID != "" {
		return m.Source, m.VolumeID, nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", "", err
	}
	e, err := a.Store.GetSeriesEnrichment(seriesID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "", "", nil
	case err != nil:
		return "", "", err
	case e.VolumeID > 0:
		return store.SourceComicVine, strconv.Itoa(e.VolumeID), nil
	case e.GCDSeriesID > 0:
		return store.SourceGCD, strconv.Itoa(int(e.GCDSeriesID)), nil
	}
	return "", "", nil
}

// MatchInfo tells about a series' match. It never asks ComicVine: someone is only
// looking at the series.
func (a *Admin) MatchInfo(seriesID string) (MatchInfo, error) {
	source, vol, err := a.volumeOf(seriesID)
	if err != nil || vol == "" {
		return MatchInfo{}, err
	}
	info := MatchInfo{Source: source, VolumeID: vol, URL: volumeURL(source, vol)}
	var numbers []string
	if a.matcher() != nil {
		if numbers, err = a.matcher().NumbersIn(source, vol); err != nil {
			numbers = nil // the page can do without
		}
	}
	if len(numbers) == 0 && a.Vine != nil && source == store.SourceComicVine {
		n, _ := strconv.Atoi(vol)
		for _, i := range a.Vine.Client.SavedIssues(n) {
			numbers = append(numbers, i.Number)
		}
	}
	if len(numbers) == 0 {
		return info, nil
	}
	s, err := a.Store.GetSeries(seriesID)
	if err != nil {
		return info, err
	}
	issues, err := a.Store.ListIssues(seriesID)
	if err != nil {
		return info, err
	}
	info.Missing = enrichment.Missing(s, issues, numbers)
	return info, nil
}

// ErrNoWayBack is for details whose match can't be asked any more.
var ErrNoWayBack = errors.New("the match's own details can't be had")

// DetailsAgain gets what the match says about a series, so that nothing is taken
// away that can't be had back, and returns what writes it. Without a match that
// is nothing.
func (a *Admin) DetailsAgain(seriesID string) (apply func() error, err error) {
	source, vol, err := a.volumeOf(seriesID)
	if err != nil {
		return nil, err
	}
	m, err := a.Store.GetSeriesMatch(seriesID)
	confirmed := err == nil && m.State == store.MatchStateConfirmed
	if vol == "" && !confirmed {
		return func() error { return nil }, nil
	}
	if a.matcher() != nil && confirmed && !a.onlyOnline(source, vol) {
		again := func() error { return a.matcher().Apply(seriesID) }
		return again, again() // what was typed is still marked as that
	}
	if a.Vine != nil && source == store.SourceComicVine {
		apply, err = a.Vine.Refetch(seriesID)
		return apply, vineErr(err)
	}
	return nil, ErrNoWayBack
}

// DetailsError answers with why DetailsAgain couldn't.
func DetailsError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNoWayBack) {
		apiError(w, http.StatusConflict, "LCS needs your ComicVine key for that. Add it in Settings, Metadata.")
		return
	}
	apiFail(w, err)
}

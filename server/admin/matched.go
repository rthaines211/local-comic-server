package admin

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/store"
)

// volumeURL is the page about a volume, for a person to look at.
func volumeURL(source, volumeID string) string {
	n, err := strconv.Atoi(volumeID)
	if err != nil || n <= 0 {
		return ""
	}
	if source == store.SourceGCD {
		return "https://www.comics.org/series/" + volumeID + "/"
	}
	return comicvine.VolumeURL(n)
}

func (a *Admin) dataHit(source string, v localcv.Volume) VolumeHit {
	id := strconv.FormatInt(v.VolumeID, 10)
	return VolumeHit{Source: source, VolumeID: id, Name: v.Name, Year: v.StartYear, Publisher: v.Publisher,
		IssueCount: v.IssueCount, CoverURL: a.matcher().VolumeCoverURL(source, id), URL: volumeURL(source, id), aliases: v.Aliases}
}

// addressed is the one series that a pasted ComicVine address is about, nil when
// there is none.
func (a *Admin) addressed(volume, issue int) (*VolumeHit, error) {
	one := func(h VolumeHit) *VolumeHit {
		h.Likely = true // it was named, so nothing is to be weighed
		return &h
	}
	if a.matcher() != nil {
		id := int64(volume)
		if issue > 0 {
			if i, err := a.matcher().LookupIssue(store.SourceComicVine, strconv.Itoa(issue)); err == nil {
				id = i.VolumeID
			}
		}
		if id > 0 {
			v, err := a.matcher().LookupVolume(store.SourceComicVine, strconv.FormatInt(id, 10))
			if err == nil {
				return one(a.dataHit(store.SourceComicVine, *v)), nil
			}
			if !errors.Is(err, localcv.ErrNotFound) {
				return nil, err
			}
		}
	}
	if a.Vine == nil {
		return nil, nil
	}
	if issue > 0 {
		var err error
		if volume, err = a.Vine.Client.IssueVolume(issue); err != nil || volume == 0 {
			return nil, unknown(err)
		}
	}
	v, err := a.Vine.Client.GetVolume(volume)
	if err != nil {
		return nil, unknown(err)
	}
	h := vineHit(enrichment.NewCandidate(v.Volume))
	h.Online = a.matcher() != nil
	return one(h), nil
}

// unknown is err as an answer for the app, nil when it only says that ComicVine
// has no such page.
func unknown(err error) error {
	if errors.Is(err, comicvine.ErrNotFound) {
		return nil
	}
	return vineErr(err)
}

// onlineSearch is what ComicVine finds beyond the matching data file, which ends
// on the day it was made.
func (a *Admin) onlineSearch(q string, want *enrichment.Wanted) ([]VolumeHit, error) {
	if a.matcher() == nil || a.Vine == nil || q == "" {
		return nil, nil
	}
	hits, err := a.vineHits(q, want)
	if err != nil {
		return nil, err
	}
	hits = slices.DeleteFunc(hits, func(h VolumeHit) bool {
		_, err := a.matcher().LookupVolume(h.Source, h.VolumeID)
		return err == nil
	})
	for i := range hits {
		hits[i].Online, hits[i].Likely = true, false // the file's own come first
	}
	return hits, nil
}

// onlyOnline is whether a volume isn't in the matching data file, so that its
// details have to come from ComicVine.
func (a *Admin) onlyOnline(source, vol string) bool {
	if a.matcher() == nil || a.Vine == nil || source != store.SourceComicVine {
		return false
	}
	_, err := a.matcher().LookupVolume(source, vol)
	return errors.Is(err, localcv.ErrNotFound)
}

// pickOnline is pick for a volume that is newer than the matching data file.
func (a *Admin) pickOnline(ctx context.Context, id, vol string, before *store.SeriesMatch, issues []store.IssueMatch) error {
	if err := a.vinePick(ctx, id, store.SourceComicVine, vol, true); err != nil {
		return err // nothing has changed
	}
	if err := a.Store.KeepMatchBefore(id, before, issues); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if err := a.Store.RestoreSeriesMatch(id, &store.SeriesMatch{Source: store.SourceComicVine, VolumeID: vol,
		State: store.MatchStateConfirmed, Method: store.MethodOnline, Candidates: "[]", Penalties: "{}",
		ConfirmedAt: now, ConfirmedBy: "human", UpdatedAt: now}, nil); err != nil {
		return err
	}
	ids, err := a.Store.IssueIDsForSeries(id)
	if err != nil {
		return err
	}
	a.queueWriteback(ids)
	return nil
}

// MatchedItem is a series that LCS matched without asking anyone.
type MatchedItem struct {
	SeriesID      string    `json:"series_id"`
	Name          string    `json:"name"`
	Year          int       `json:"year"` // that the folder or a person says, 0 for none
	IssueCount    int       `json:"issue_count"`
	LocalCoverURL string    `json:"local_cover_url"`
	Match         VolumeHit `json:"match"`
	At            int64     `json:"at"` // unix ms
	annual
}

// annual is for a series of annuals that is shown inside another.
type annual struct {
	ParentID   string `json:"parent_id,omitempty"`
	ParentName string `json:"parent_name,omitempty"`
}

// annuals tells which series a series of annuals is shown in.
func (a *Admin) annuals() (func(id string) annual, error) {
	parents, err := a.Store.AnnualParents()
	if err != nil {
		return nil, err
	}
	return func(id string) annual {
		parent := parents[id]
		if parent == "" {
			return annual{}
		}
		s, err := a.Store.GetSeries(parent)
		if err != nil {
			return annual{}
		}
		return annual{ParentID: parent, ParentName: s.Name}
	}, nil
}

// apiMatched lists the series LCS matched by itself, the newest first. It asks
// ComicVine nothing: a library has many.
func (a *Admin) apiMatched(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	rows, err := a.Store.ListMatchedByItself(a.matcher() != nil)
	if err != nil {
		apiFail(w, err)
		return
	}
	inside, err := a.annuals()
	if err != nil {
		apiFail(w, err)
		return
	}
	items := make([]MatchedItem, 0, len(rows))
	for _, m := range rows {
		it := MatchedItem{SeriesID: m.SeriesID, Name: m.Name, Year: m.Year, IssueCount: m.Issues, At: m.At,
			LocalCoverURL: "/library/" + m.SeriesID + "/cover", annual: inside(m.SeriesID)}
		it.Match = a.savedHit(m)
		items = append(items, it)
	}
	apiJSON(w, map[string]any{"count": len(items), "items": items})
}

// savedHit is what a series is matched to, from what is on this Mac.
func (a *Admin) savedHit(m store.MatchedSeries) VolumeHit {
	if a.matcher() != nil {
		if v, err := a.matcher().LookupVolume(m.Source, m.VolumeID); err == nil {
			return a.dataHit(m.Source, *v)
		}
	}
	h := VolumeHit{Source: m.Source, VolumeID: m.VolumeID, Name: m.VolumeName, Publisher: m.Publisher, URL: volumeURL(m.Source, m.VolumeID)}
	if m.VolumeYear > 0 {
		h.Year = strconv.Itoa(m.VolumeYear)
	}
	if n, err := strconv.Atoi(m.VolumeID); err == nil && a.Vine != nil && m.Source == store.SourceComicVine {
		if v := a.Vine.Client.SavedVolume(n); v != nil {
			return vineHit(enrichment.NewCandidate(*v))
		}
	}
	return h
}

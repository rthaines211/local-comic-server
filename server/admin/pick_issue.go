package admin

import (
	"cmp"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// Someone can say which issue one comic is, for what its number doesn't settle: a
// variant, an extra, a book in a volume of its own.

// VolumeIssue is one of the issues to pick from.
type VolumeIssue struct {
	ID        int    `json:"id"`
	Number    string `json:"number"`
	Title     string `json:"title"`
	CoverDate string `json:"cover_date"`
	URL       string `json:"url"`
}

// IssueChoices is what GET /comics/{id}/match answers.
type IssueChoices struct {
	IssueID int              `json:"issue_id"`         // the one it has now, 0 for none
	ByHand  bool             `json:"by_hand"`          // someone picked it, 0 included
	Picked  *store.IssuePick `json:"picked,omitempty"` // what they picked, for an undo
	Volume  *VolumeHit       `json:"volume,omitempty"` // whose issues these are
	Issues  []VolumeIssue    `json:"issues"`
	Suggest int              `json:"suggest,omitempty"` // the one asked for by its address
}

// volumeIssues is a ComicVine volume with its issues, from the matching data file or,
// when that hasn't got it, from ComicVine. nil when neither knows it. details gives
// what a comic gets that is one of them.
func (a *Admin) volumeIssues(volume int) (hit *VolumeHit, issues []VolumeIssue, details func(id int) (store.IssueEnrichment, error), err error) {
	add := func(id int, number, title, date string) {
		issues = append(issues, VolumeIssue{ID: id, Number: number, Title: title, CoverDate: date, URL: comicvine.IssueURL(id)})
	}
	if m := a.matcher(); m != nil {
		v, err := m.LookupVolume(store.SourceComicVine, strconv.Itoa(volume))
		if err == nil {
			list, err := m.IssuesIn(int64(volume))
			if err != nil {
				return nil, nil, nil, err
			}
			for _, i := range list {
				add(int(i.IssueID), i.IssueNumber, i.IssueName, i.CoverDate)
			}
			h := a.dataHit(store.SourceComicVine, *v)
			return &h, issues, m.DetailsOf, nil
		}
		if !errors.Is(err, localcv.ErrNotFound) {
			return nil, nil, nil, err
		}
	}
	if a.Vine == nil {
		return nil, nil, nil, nil
	}
	vd, list, err := a.Vine.Volume(volume)
	if errors.Is(err, comicvine.ErrNotFound) {
		return nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, vineErr(err)
	}
	for _, i := range list {
		add(i.ID, i.Number, i.Title, i.CoverDate)
	}
	h := vineHit(enrichment.NewCandidate(vd.Volume))
	h.Online = a.matcher() != nil
	return &h, issues, func(id int) (store.IssueEnrichment, error) {
		return a.Vine.DetailsOf(vd.Name, list, id)
	}, nil
}

// place puts issues in the order of their numbers, and ones without at the end.
func place(number string) float64 {
	n, err := strconv.ParseFloat(parse.NormalizeNumber(number), 64)
	if err != nil {
		return math.Inf(1)
	}
	return n
}

func (a *Admin) apiIssueChoices(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	id := r.PathValue("id")
	comic, err := a.Store.GetIssue(id)
	if err != nil {
		apiError(w, http.StatusNotFound, "comic not found")
		return
	}
	out := IssueChoices{Issues: []VolumeIssue{}}
	if e, err := a.Store.GetIssueEnrichment(id); err == nil {
		out.IssueID = e.VineID
	} else if !errors.Is(err, store.ErrNotFound) {
		apiFail(w, err)
		return
	}
	pick, err := a.Store.GetIssuePick(id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		apiFail(w, err)
		return
	}
	out.ByHand, out.Picked = pick != nil, pick

	volume := 0
	q := r.URL.Query()
	switch address := strings.TrimSpace(q.Get("address")); {
	case address != "":
		v, issue, ok := comicvine.ParseAddress(address)
		if !ok {
			apiError(w, http.StatusBadRequest, "That isn't the address of a series or an issue on ComicVine.")
			return
		}
		h, err := a.addressed(v, issue)
		if err != nil {
			apiFail(w, err)
			return
		}
		if h == nil {
			apiError(w, http.StatusNotFound, "ComicVine has nothing at that address.")
			return
		}
		volume, _ = strconv.Atoi(h.VolumeID)
		out.Suggest = issue
	case q.Get("volume") != "":
		if volume, err = strconv.Atoi(q.Get("volume")); err != nil {
			apiError(w, http.StatusBadRequest, "invalid volume")
			return
		}
	case pick != nil && pick.VolumeID != 0:
		volume = pick.VolumeID
	default:
		source, vol, err := a.volumeOf(comic.SeriesID)
		if err != nil {
			apiFail(w, err)
			return
		}
		if source == store.SourceComicVine {
			volume, _ = strconv.Atoi(vol)
		}
	}
	if volume > 0 {
		hit, issues, _, err := a.volumeIssues(volume)
		if err != nil {
			apiFail(w, err)
			return
		}
		out.Volume = hit
		out.Issues = append(out.Issues, issues...)
		slices.SortStableFunc(out.Issues, func(x, y VolumeIssue) int { return cmp.Compare(place(x.Number), place(y.Number)) })
	}
	apiJSON(w, out)
}

// apiPickIssue makes an issue the comic's own: {"volume_id": 1, "issue_id": 2}, or
// issue_id 0 for none, which leaves the comic with what its file says. It answers with
// the pick it had before, null for none, for an undo.
func (a *Admin) apiPickIssue(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	var p store.IssuePick
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil || p.IssueID < 0 || p.IssueID > 0 && p.VolumeID <= 0 {
		apiError(w, http.StatusBadRequest, "invalid body")
		return
	}
	id := r.PathValue("id")
	comic, err := a.Store.GetIssue(id)
	if err != nil {
		apiError(w, http.StatusNotFound, "comic not found")
		return
	}
	before, err := a.Store.GetIssuePick(id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		apiFail(w, err)
		return
	}
	var e store.IssueEnrichment
	if p.IssueID == 0 {
		p.VolumeID = 0
	} else {
		_, issues, details, err := a.volumeIssues(p.VolumeID)
		if err != nil {
			apiFail(w, err)
			return
		}
		if !slices.ContainsFunc(issues, func(i VolumeIssue) bool { return i.ID == p.IssueID }) {
			apiError(w, http.StatusConflict, "That series doesn't have this issue.")
			return
		}
		if e, err = details(p.IssueID); err != nil {
			apiFail(w, err)
			return
		}
	}
	e.IssueID = id
	if err := a.Store.PickIssue(p, e, time.Now()); err != nil {
		apiFail(w, err)
		return
	}
	a.issueChanged(comic)
	apiJSON(w, map[string]any{"before": before})
}

func (a *Admin) apiUnpickIssue(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	id := r.PathValue("id")
	comic, err := a.Store.GetIssue(id)
	if err == nil {
		err = a.Store.UnpickIssue(id)
	}
	if errors.Is(err, store.ErrNotFound) {
		apiError(w, http.StatusNotFound, "No one picked an issue for this comic.")
		return
	}
	if err != nil {
		apiFail(w, err)
		return
	}
	if err := a.matchOne(comic); err != nil {
		apiFail(w, err)
		return
	}
	a.issueChanged(comic)
	w.WriteHeader(http.StatusNoContent)
}

// matchOne gives a comic what the match of its series says again.
func (a *Admin) matchOne(comic *store.Issue) error {
	if m, err := a.Store.GetSeriesMatch(comic.SeriesID); err == nil && a.matcher() != nil &&
		m.State == store.MatchStateConfirmed && !a.onlyOnline(m.Source, m.VolumeID) {
		return a.matcher().Apply(comic.SeriesID)
	}
	if a.Vine != nil {
		return a.Vine.Renumbered(comic.SeriesID, comic.ID)
	}
	return nil
}

func (a *Admin) issueChanged(comic *store.Issue) {
	if err := a.Store.EnqueueWriteback(comic.ID); err != nil {
		log.Printf("match: writeback of %s: %v", comic.ID, err)
	}
	if err := a.Store.TouchSeries(comic.SeriesID); err != nil {
		log.Printf("match: %v", err)
	}
	if a.Vine != nil {
		a.Vine.Kick() // who made it
	}
}

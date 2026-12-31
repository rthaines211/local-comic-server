package admin

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/match"
	"github.com/rthaines211/gutter-server/store"
)

// Accepting several guesses at once. The app sends exactly what the person looked
// over, so a guess that changed since is refused and stays in the queue.

type acceptItem struct {
	SeriesID string `json:"series_id"`
	Source   string `json:"source"`
	VolumeID string `json:"volume_id"`
}

type acceptAnswer struct {
	Done   []string `json:"done"`   // series
	Failed []string `json:"failed"` // left as they were
}

// maxAccept is how many go in one request: with a matching data file each writes
// its details before the answer.
const maxAccept = 100

var errChanged = errors.New("the guess changed since")

func (a *Admin) apiReviewAccept(w http.ResponseWriter, r *http.Request) {
	a.each(w, r, a.accept, a.vineAccept)
	if a.matcher() == nil && a.Vine != nil {
		a.Vine.Kick()
	}
}

func (a *Admin) apiReviewAcceptUndo(w http.ResponseWriter, r *http.Request) {
	a.each(w, r, a.undoAccept, a.vineUndoAccept)
}

func (a *Admin) each(w http.ResponseWriter, r *http.Request, withData, withKey func(context.Context, acceptItem) error) {
	if !a.matchingOn(w) {
		return
	}
	var body struct {
		Items []acceptItem `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Items) == 0 || len(body.Items) > maxAccept {
		apiError(w, http.StatusBadRequest, "items required, at most "+strconv.Itoa(maxAccept))
		return
	}
	do := withData
	if a.matcher() == nil {
		do = withKey
	}
	out := acceptAnswer{Done: []string{}, Failed: []string{}}
	for _, it := range body.Items {
		if err := a.noted(it.SeriesID, func() error { return do(r.Context(), it) }); err != nil {
			log.Printf("review: %s to %s %s: %v", it.SeriesID, it.Source, it.VolumeID, err)
			out.Failed = append(out.Failed, it.SeriesID)
			continue
		}
		out.Done = append(out.Done, it.SeriesID)
	}
	apiJSON(w, out)
}

func (a *Admin) accept(ctx context.Context, it acceptItem) error {
	m, err := a.Store.GetSeriesMatch(it.SeriesID)
	if err != nil {
		return err
	}
	if m.DontMatch || m.State == store.MatchStateConfirmed || m.Source != it.Source || m.VolumeID != it.VolumeID {
		return errChanged
	}
	return a.pick(ctx, it.SeriesID, it.Source, it.VolumeID, false)
}

func (a *Admin) undoAccept(_ context.Context, it acceptItem) error {
	m, err := a.Store.GetSeriesMatch(it.SeriesID)
	if err != nil {
		return err
	}
	if m.State != store.MatchStateConfirmed || m.Source != it.Source || m.VolumeID != it.VolumeID {
		return errChanged // someone decided otherwise
	}
	return a.resetMatch(it.SeriesID)
}

// vineAccept only notes the choice: the worker gets the details, as fast as
// ComicVine allows, also when it can't be reached just now.
func (a *Admin) vineAccept(_ context.Context, it acceptItem) error {
	st, err := a.Store.GetEnrichmentState(it.SeriesID)
	if err != nil {
		return err
	}
	var cands []enrichment.Candidate
	if err := json.Unmarshal([]byte(st.Candidates), &cands); err != nil {
		return err
	}
	n, _ := strconv.Atoi(it.VolumeID)
	if it.Source != store.SourceComicVine || st.Status != "pending_review" ||
		!slices.ContainsFunc(cands, func(c enrichment.Candidate) bool { return c.VolumeID == n }) {
		return errChanged
	}
	return a.Store.SetEnrichmentChosen(it.SeriesID, n)
}

func (a *Admin) vineUndoAccept(_ context.Context, it acceptItem) error {
	st, err := a.Store.GetEnrichmentState(it.SeriesID)
	if err != nil {
		return err
	}
	if strconv.Itoa(st.ChosenVolumeID) != it.VolumeID || st.Status != "queued" && st.Status != "enriched" {
		return errChanged
	}
	return a.Vine.Reset(it.SeriesID)
}

func factsOf(hits []VolumeHit) []enrichment.Facts {
	out := make([]enrichment.Facts, len(hits))
	for i, h := range hits {
		out[i] = hitFacts(h)
	}
	return out
}

// dataLikely is whether a guess from a matching data file is nearly sure: a comic's
// first page is in the volume and nothing disagreed, or the names say so and no
// other volume of the name could be meant.
func (a *Admin) dataLikely(it ReviewItem, m store.SeriesMatch) bool {
	if m.State != store.MatchStateHighConfidence || m.VolumeID == "" ||
		m.Source != it.GuessSource || m.VolumeID != it.GuessVolumeID || m.Penalties != "" && m.Penalties != "{}" {
		return false
	}
	if m.Method == match.MethodFirstPageMD5 {
		return true
	}
	s, err := a.Store.GetSeries(m.SeriesID)
	if err != nil {
		return false
	}
	want, err := enrichment.WantedFor(a.Store, s)
	if err != nil {
		return false
	}
	named, err := a.matcher().VolumesNamed(m.Source, want.Name)
	if err != nil {
		return false
	}
	hits := make([]VolumeHit, 0, len(named))
	for _, v := range named {
		hits = append(hits, VolumeHit{Source: m.Source, VolumeID: strconv.FormatInt(v.VolumeID, 10), Name: v.Name,
			Year: v.StartYear, Publisher: v.Publisher, IssueCount: v.IssueCount, aliases: v.Aliases})
	}
	likeliestFirst([]enrichment.Wanted{want}, hits)
	return len(hits) > 0 && hits[0].VolumeID == m.VolumeID && enrichment.NearlySure(want, factsOf(hits))
}

// deciding keeps the matcher from writing a guess over what a person decides just
// then.
func (a *Admin) deciding(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.matcher() != nil {
			defer a.matcher().Decide()()
		}
		h(w, r)
	}
}

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/match"
	"github.com/rthaines211/gutter-server/store"
)

// Matching works two ways. With a matching data file (a.matcher()), series_match
// says what each series is. With only a ComicVine API key (a.Vine, and a.matcher()
// nil), enrichment_state and series_enrichment do. This file gives the app one
// view of both.

// SeriesMatchInfo is what one series is matched to.
type SeriesMatchInfo struct {
	SeriesID string `json:"series_id"`
	Name     string `json:"name"`
	// State: matched; unsure (needs a person); no_match (nothing found);
	// skipped (a person said it has none); waiting (not looked up yet);
	// collection (a folder of separate books).
	State string `json:"state"`
	// Auto is true when nobody confirmed the match.
	Auto  bool       `json:"auto,omitempty"`
	Match *VolumeHit `json:"match,omitempty"` // when matched
}

const (
	matchMatched    = "matched"
	matchUnsure     = "unsure"
	matchNone       = "no_match"
	matchSkipped    = "skipped"
	matchWaiting    = "waiting"
	matchCollection = "collection"
)

func (a *Admin) apiReviewGet(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	id := r.PathValue("id")
	s, err := a.Store.GetSeries(id)
	if err != nil {
		apiFail(w, err)
		return
	}
	info := SeriesMatchInfo{SeriesID: id, Name: s.Name, State: matchWaiting}
	fill := a.fillMatch
	if a.matcher() == nil {
		fill = a.vineFillMatch
	}
	if err := fill(&info); err != nil {
		apiFail(w, err)
		return
	}
	apiJSON(w, info)
}

// fillMatch reads the match from series_match.
func (a *Admin) fillMatch(info *SeriesMatchInfo) error {
	m, err := a.Store.GetSeriesMatch(info.SeriesID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	switch {
	case m.DontMatch:
		info.State = matchSkipped
	case m.State == store.MatchStateConfirmed && m.VolumeID == "", m.State == store.MatchStateCollection:
		info.State = matchCollection
	case m.State == store.MatchStateConfirmed:
		info.State, info.Auto = matchMatched, m.ConfirmedBy == "pipeline"
		info.Match = &VolumeHit{Source: m.Source, VolumeID: m.VolumeID, URL: volumeURL(m.Source, m.VolumeID)}
		if v, err := a.matcher().LookupVolume(m.Source, m.VolumeID); err == nil {
			info.Match.Name, info.Match.Year, info.Match.Publisher = v.Name, v.StartYear, v.Publisher
			info.Match.IssueCount = v.IssueCount
			info.Match.CoverURL = a.matcher().VolumeCoverURL(m.Source, m.VolumeID)
		} else if e, err := a.Store.GetSeriesEnrichment(info.SeriesID); err == nil && strconv.Itoa(e.VolumeID) == m.VolumeID {
			// Matched with a ComicVine key, and newer than the file.
			info.Match.Name, info.Match.Publisher = e.VolumeName, e.Publisher
			if e.StartYear > 0 {
				info.Match.Year = strconv.Itoa(e.StartYear)
			}
		}
	case m.State == store.MatchStateNoMatch:
		info.State = matchNone
	default:
		info.State = matchUnsure
	}
	return nil
}

// pick makes a volume the series' match and confirms it, or changes nothing.
// ErrAlreadyConfirmed when it has a confirmed match and replace is false.
func (a *Admin) pick(ctx context.Context, id, source, vol string, replace bool) error {
	if source != store.SourceComicVine && source != store.SourceGCD || source == store.SourceGCD && !a.matcher().HasGCD() {
		return ErrBadSource
	}
	s, err := a.Store.GetSeries(id)
	if err != nil {
		return err
	}
	if store.FolderOffline(s.FolderPath) {
		return match.ErrOffline
	}
	before, err := a.Store.GetSeriesMatch(id)
	if errors.Is(err, store.ErrNotFound) { // added since the last match run
		before = nil
	} else if err != nil {
		return err
	}
	if before != nil && before.State == store.MatchStateConfirmed && !replace {
		return ErrAlreadyConfirmed
	}
	issues, err := a.Store.ListIssueMatchesForSeries(id)
	if err != nil {
		return err
	}

	if a.onlyOnline(source, vol) {
		return a.pickOnline(ctx, id, vol, before, issues)
	}

	// A pick that doesn't take leaves the series as it was.
	putBack := func() {
		if err := a.Store.RestoreSeriesMatch(id, before, issues); err != nil {
			log.Printf("match: put back %s: %v", id, err)
		}
	}
	if err := a.repick(ctx, id, source, vol, before, len(issues)); err != nil {
		putBack()
		return err
	}
	if err := a.Store.KeepMatchBefore(id, before, issues); err != nil {
		putBack()
		return err
	}
	// The old match's titles and dates would stay on issues the new one lacks.
	if err := a.Store.ClearMatchDetails(id); err != nil {
		return err
	}
	a.keepWorkerOff(id)
	if err := a.confirm(id); err != nil {
		putBack()
		if before != nil && before.State == store.MatchStateConfirmed {
			if err := a.matcher().Apply(id); err != nil {
				log.Printf("match: put back %s: %v", id, err)
			}
		}
		return err
	}
	return a.Store.TouchSeries(id)
}

func (a *Admin) repick(ctx context.Context, id, source, vol string, before *store.SeriesMatch, issues int) error {
	sameGuess := before != nil && before.State != store.MatchStateConfirmed &&
		before.Source == source && before.VolumeID == vol && issues > 0
	if sameGuess {
		// Keeps the issues it already bound, some perhaps by hand.
		if err := a.setVolume(ctx, id, source, vol); err != nil {
			return err
		}
	} else {
		// Another series than before: its issues are bound anew, or they'd
		// keep the old one's titles and dates.
		if err := a.bindAnew(ctx, id, source, vol); err != nil {
			return err
		}
	}
	if before != nil && before.DontMatch {
		if err := a.Store.SetDontMatch(id, false); err != nil {
			return err
		}
	}
	return a.pickTook(id, source, vol)
}

// noMatch takes the match and its details off and excludes the series from
// matching.
func (a *Admin) noMatch(id string) error { return a.clearMatch(id, true) }

// resetMatch takes the match and its details off and puts the series back in
// the queue.
func (a *Admin) resetMatch(id string) error { return a.clearMatch(id, false) }

func (a *Admin) clearMatch(id string, dontMatch bool) error {
	if _, err := a.Store.GetSeries(id); err != nil {
		return err
	}
	m, err := a.Store.GetSeriesMatch(id)
	if errors.Is(err, store.ErrNotFound) {
		m = &store.SeriesMatch{SeriesID: id, Source: store.SourceComicVine, State: store.MatchStateNoMatch, UpdatedAt: time.Now().UnixMilli()}
		err = a.Store.UpsertSeriesMatch(*m)
	}
	if err != nil {
		return err
	}
	if err := a.Store.ClearMatchDetails(id); err != nil {
		return err
	}
	if m.State == store.MatchStateConfirmed {
		if err := a.toGuess(*m); err != nil {
			return err
		}
	}
	if err := a.Store.SetDontMatch(id, dontMatch); err != nil {
		return err
	}
	a.keepWorkerOff(id)
	return a.Store.TouchSeries(id)
}

// toGuess makes a confirmed match a guess again. One a person picked was never
// LCS's guess: what it took the place of comes back instead, ties to issues and all.
func (a *Admin) toGuess(m store.SeriesMatch) error {
	now := time.Now().UnixMilli()
	if done, err := a.Store.RestoreMatchBefore(m.SeriesID, now); err != nil || done {
		return err
	}
	ims, err := a.Store.ListIssueMatchesForSeries(m.SeriesID)
	if err != nil {
		return err
	}
	return a.Store.SetSeriesMatchState(m.SeriesID, deriveUnconfirmState(m.VolumeID, m.Penalties, len(ims) > 0), now)
}

// keepWorkerOff stops the ComicVine worker from guessing at a series a person
// decided about. It only runs beside a matching data file when there's a key.
func (a *Admin) keepWorkerOff(id string) {
	if a.Vine == nil {
		return
	}
	if err := a.Store.SetEnrichmentState(id, "skipped", 0); err != nil {
		log.Printf("match: %s: %v", id, err)
	}
}

// The rest works from a ComicVine key alone.

// errVine is any failure to get an answer from ComicVine but a refused key or
// a used-up limit.
var errVine = errors.New("no answer from ComicVine")

func vineErr(err error) error {
	if err == nil || errors.Is(err, comicvine.ErrKey) || errors.Is(err, comicvine.ErrLimit) || errors.Is(err, store.ErrNotFound) {
		return err
	}
	return fmt.Errorf("%w: %v", errVine, err)
}

func vineHit(c enrichment.Candidate) VolumeHit {
	h := VolumeHit{Source: store.SourceComicVine, VolumeID: strconv.Itoa(c.VolumeID), Name: c.Name,
		Publisher: c.Publisher, IssueCount: c.IssueCount, CoverURL: c.CoverURL, books: enrichment.Books(c.Snippet), aliases: c.Aliases,
		URL: comicvine.VolumeURL(c.VolumeID), Description: c.Snippet}
	if c.StartYear > 0 {
		h.Year = strconv.Itoa(c.StartYear)
	}
	return h
}

// vineCandidates are what a series could be, likeliest first. They're put in
// order here, not only when they were looked up, because the series may have
// more issues since.
func (a *Admin) vineCandidates(st store.EnrichmentState, s *store.Series) []VolumeHit {
	hits, _ := a.vineChoices(st, s)
	return hits
}

// vineChoices is vineCandidates, and whether the first is nearly sure.
func (a *Admin) vineChoices(st store.EnrichmentState, s *store.Series) ([]VolumeHit, bool) {
	var cands []enrichment.Candidate
	if err := json.Unmarshal([]byte(st.Candidates), &cands); err != nil {
		return nil, false
	}
	out := make([]VolumeHit, 0, len(cands))
	for _, c := range cands {
		out = append(out, vineHit(c))
	}
	want, err := enrichment.WantedFor(a.Store, s)
	if err != nil {
		log.Printf("match: %s: %v", s.ID, err)
		return out, false
	}
	likeliestFirst([]enrichment.Wanted{want}, out)
	return out, enrichment.NearlySure(want, factsOf(out))
}

func (a *Admin) vineReviewList(w http.ResponseWriter) {
	states, err := a.Store.ListUnsureEnrichment()
	if err != nil {
		apiFail(w, err)
		return
	}
	inside, err := a.annuals()
	if err != nil {
		apiFail(w, err)
		return
	}
	items := make([]ReviewItem, 0, len(states))
	until := time.Now().Add(fitsTime)
	for _, st := range states {
		s, err := a.Store.GetSeries(st.SeriesID)
		if err != nil {
			continue // deleted since
		}
		it := ReviewItem{SeriesID: s.ID, Name: s.Name, State: store.MatchStateNoMatch, LocalCoverURL: "/library/" + s.ID + "/cover", annual: inside(s.ID)}
		if st.Failure != "" {
			it.Reason = "LCS tried five times to look this series up and got an error each time (" + st.Failure + ")."
		}
		if mixed, err := enrichment.MixedReason(a.Store, s); err != nil {
			log.Printf("match: %s: %v", s.ID, err)
		} else if mixed != "" {
			it.Reason = mixed
		}
		if st.Status == "pending_review" {
			it.Candidates, it.Likely = a.vineChoices(st, s)
			a.tellFor(s.ID, it.Candidates, until)
		}
		if len(it.Candidates) > 0 {
			g := it.Candidates[0]
			it.State = store.MatchStateAmbiguous
			it.GuessVolumeID, it.GuessSource, it.GuessName = g.VolumeID, g.Source, g.Name
			it.GuessPublisher, it.GuessYear = g.Publisher, g.Year
			it.GuessIssueCount, it.GuessCoverURL = g.IssueCount, g.CoverURL
			it.GuessURL, it.GuessAlsoNamed = g.URL, g.AlsoNamed
		}
		items = append(items, it)
	}
	waiting, err := a.Store.CountSeriesNotLookedUp()
	if err != nil {
		apiFail(w, err)
		return
	}
	out := map[string]any{"count": len(items), "items": items, "waiting": waiting}
	if err := a.reviewExtras(out); err != nil {
		apiFail(w, err)
		return
	}
	if p := enrichment.ProblemCode(a.Vine.Problem()); p != "" {
		out["problem"] = p
		// When it's tried again by itself, in unix ms.
		if progress, err := a.Vine.Progress(); err == nil && progress.ContinuesAt > 0 {
			out["continues_at"] = progress.ContinuesAt
		}
	}
	apiJSON(w, out)
}

func (a *Admin) vineFillMatch(info *SeriesMatchInfo) error {
	st, err := a.Store.GetEnrichmentState(info.SeriesID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if st != nil {
		switch st.Status {
		case "pending_review":
			info.State = matchUnsure
		case "unmatched":
			info.State = matchNone
		case "skipped", "skipped_manual":
			info.State = matchSkipped
		case "enriched":
			info.State = matchCollection // unless it has a volume
		}
	}
	e, err := a.Store.GetSeriesEnrichment(info.SeriesID)
	if errors.Is(err, store.ErrNotFound) || err == nil && e.VolumeID == 0 {
		if st != nil && st.Status == "queued" && st.ChosenVolumeID != 0 {
			// Accepted, and its details are still to come.
			info.State = matchMatched
			info.Match = &VolumeHit{Source: store.SourceComicVine, VolumeID: strconv.Itoa(st.ChosenVolumeID), URL: comicvine.VolumeURL(st.ChosenVolumeID)}
			if s, err := a.Store.GetSeries(info.SeriesID); err == nil {
				for _, h := range a.vineCandidates(*st, s) {
					if h.VolumeID == info.Match.VolumeID {
						h.Likely = false
						info.Match = &h
					}
				}
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	info.State, info.Auto = matchMatched, e.Status == "auto"
	h := VolumeHit{Source: store.SourceComicVine, VolumeID: strconv.Itoa(e.VolumeID), Name: e.VolumeName, Publisher: e.Publisher,
		URL: comicvine.VolumeURL(e.VolumeID)}
	if e.StartYear > 0 {
		h.Year = strconv.Itoa(e.StartYear)
	}
	// On disk since the match was made, so this seldom asks ComicVine.
	if v, err := a.Vine.Client.GetVolume(e.VolumeID); err == nil {
		h = vineHit(enrichment.NewCandidate(v.Volume))
	}
	info.Match = &h
	return nil
}

// vineHits is what ComicVine finds for a person's words.
func (a *Admin) vineHits(q string, want *enrichment.Wanted) ([]VolumeHit, error) {
	if q == "" {
		return nil, nil
	}
	found, err := a.Vine.Search(q)
	if err != nil {
		return nil, vineErr(err)
	}
	var hits []VolumeHit
	for _, c := range found {
		hits = append(hits, vineHit(c))
	}
	if means := enrichment.Typed(q, want); len(means) > 0 {
		likeliestFirst(means, hits)
		hits = worthShowing(means, hits)
	}
	return hits, nil
}

// worthShowing cuts an ordered answer to 30, but keeps every one of a name
// asked for: ComicVine knows 72 named just Batman. An app draws a cover each.
func worthShowing(means []enrichment.Wanted, hits []VolumeHit) []VolumeHit {
	n := 0
	return slices.DeleteFunc(hits, func(h VolumeHit) bool {
		n++
		return n > 30 && !slices.ContainsFunc(means, func(w enrichment.Wanted) bool {
			return enrichment.NormalizeName(w.Name) == enrichment.NormalizeName(h.Name)
		})
	})
}

func (a *Admin) vineConfirm(id string) error {
	st, err := a.Store.GetEnrichmentState(id)
	if err != nil {
		return err
	}
	s, err := a.Store.GetSeries(id)
	if err != nil {
		return err
	}
	cands := a.vineCandidates(*st, s)
	if st.Status != "pending_review" || len(cands) == 0 {
		return ErrNoVolume
	}
	return a.vinePick(context.Background(), id, store.SourceComicVine, cands[0].VolumeID, false)
}

func (a *Admin) vinePick(_ context.Context, id, source, vol string, replace bool) error {
	n, err := strconv.Atoi(strings.TrimSpace(vol))
	if source != store.SourceComicVine || err != nil || n <= 0 {
		return ErrBadSource
	}
	if !replace {
		if e, err := a.Store.GetSeriesEnrichment(id); err == nil && e.VolumeID != 0 && e.Status == "confirmed" {
			return ErrAlreadyConfirmed
		}
	}
	if err := a.Vine.Pick(id, n); errors.Is(err, enrichment.ErrNoneOfThem) {
		return fmt.Errorf("cannot match %s to %s %s: %w", id, source, vol, ErrNoVolume)
	} else {
		return vineErr(err)
	}
}

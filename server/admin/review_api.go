package admin

import (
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
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// ReviewItem is one series awaiting a human match decision, with the matcher's
// best guess (all guess_* fields empty/0 when there is none).
type ReviewItem struct {
	SeriesID        string `json:"series_id"`
	Name            string `json:"name"`
	State           string `json:"state"`
	LocalCoverURL   string `json:"local_cover_url"`
	GuessVolumeID   string `json:"guess_volume_id"`
	GuessSource     string `json:"guess_source"`
	GuessName       string `json:"guess_name"`
	GuessPublisher  string `json:"guess_publisher"`
	GuessYear       string `json:"guess_year"`
	GuessIssueCount int    `json:"guess_issue_count"`
	GuessCoverURL   string `json:"guess_cover_url"`
	GuessURL        string `json:"guess_url,omitempty"`        // its page, for a person
	GuessAlsoNamed  string `json:"guess_also_named,omitempty"` // see VolumeHit.AlsoNamed
	// Likely says the guess is nearly sure, so it can be accepted with others in
	// one go (POST /review/accept).
	Likely bool `json:"likely,omitempty"`
	// Reason says, to a person, why LCS couldn't look the series up; "" when it could.
	Reason string `json:"reason,omitempty"`
	// Candidates are the volumes it could be, likeliest first; only when
	// matching works from a ComicVine key alone.
	Candidates []VolumeHit `json:"candidates,omitempty"`
	annual
}

// VolumeHit is one volume search result for pinning.
type VolumeHit struct {
	Source     string `json:"source"`
	VolumeID   string `json:"volume_id"`
	Name       string `json:"name"`
	Year       string `json:"year"`
	Publisher  string `json:"publisher"`
	IssueCount int    `json:"issue_count"`
	CoverURL   string `json:"cover_url"`
	// Likely marks the first of a series' choices when it's clearly ahead of the
	// others, so an app can point it out.
	Likely bool `json:"likely,omitempty"`
	// URL is the volume's own page, for a person to look at.
	URL string `json:"url,omitempty"`
	// AlsoNamed is the other name it was found by, when it isn't its own.
	AlsoNamed string `json:"also_named,omitempty"`
	// Online says that it's from ComicVine and not in the matching data file.
	Online bool `json:"online,omitempty"`
	// Description is the first lines of what it's about.
	Description string `json:"description,omitempty"`
	// Fits is how many of the series' comics it has an issue for, and Of of how many.
	// Both are 0 when its list of issues isn't at hand.
	Fits int `json:"fits,omitempty"`
	Of   int `json:"of,omitempty"`

	books   bool // enrichment.Books
	aliases []string
}

func hitFacts(h VolumeHit) enrichment.Facts {
	year, _ := strconv.Atoi(h.Year)
	return enrichment.Facts{Name: h.Name, Year: year, Issues: h.IssueCount, Publisher: h.Publisher, Books: h.books, Aliases: h.aliases}
}

// likeliestFirst orders a series' choices, and marks the first if it's clear.
// A search can have two meanings: see enrichment.Typed.
func likeliestFirst(want []enrichment.Wanted, hits []VolumeHit) {
	enrichment.Likeliest(want, hits, hitFacts)
	for i, h := range hits {
		for _, w := range want {
			if hits[i].AlsoNamed == "" {
				hits[i].AlsoNamed = enrichment.Alias(w.Name, h.Name, h.aliases)
			}
		}
	}
	if len(hits) == 0 {
		return
	}
	// The other database's copy of the same series is no rival to it.
	var same []enrichment.Facts
	for _, h := range hits {
		if h.Source == hits[0].Source {
			same = append(same, hitFacts(h))
		}
	}
	hits[0].Likely = slices.ContainsFunc(want, func(w enrichment.Wanted) bool { return enrichment.Clear(w, same) })
}

// RegisterAPI mounts the iPad review deck's JSON routes; the global
// RequireAuth middleware covers them.
func (a *Admin) RegisterAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /review", a.apiReviewList)
	mux.HandleFunc("GET /review/search", a.apiReviewSearch)
	mux.HandleFunc("GET /review/matched", a.apiMatched)
	mux.HandleFunc("GET /review/{id}", a.apiReviewGet)
	mux.HandleFunc("POST /review/{id}/confirm", a.deciding(a.apiReviewConfirm))
	mux.HandleFunc("POST /review/{id}/volume", a.deciding(a.apiReviewVolume))
	mux.HandleFunc("POST /review/{id}/dont-match", a.deciding(a.apiReviewDontMatch))
	mux.HandleFunc("POST /review/{id}/reset", a.deciding(a.apiReviewReset))
	mux.HandleFunc("POST /review/accept", a.deciding(a.apiReviewAccept))
	mux.HandleFunc("POST /review/accept/undo", a.deciding(a.apiReviewAcceptUndo))
	mux.HandleFunc("GET /comics/{id}/match", a.apiIssueChoices)
	mux.HandleFunc("PUT /comics/{id}/match", a.deciding(a.apiPickIssue))
	mux.HandleFunc("DELETE /comics/{id}/match", a.deciding(a.apiUnpickIssue))
	mux.HandleFunc("POST /series/{id}/match-name", a.apiMatchName)
	mux.HandleFunc("GET /review/matching", a.apiMatching)
	mux.HandleFunc("GET /review/set-aside", a.apiSetAside)
	mux.HandleFunc("GET /changes", a.apiChanges)
	mux.HandleFunc("POST /changes/{id}/undo", a.deciding(a.apiUndoChange))
	mux.HandleFunc("GET /admin/match/data", a.apiMatchData)
	a.registerAdminAPI(mux)
}

func apiError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func apiJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// apiFail maps an action error to its status; unexpected errors are logged and
// returned generically.
func apiFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		apiError(w, http.StatusNotFound, "series not found")
	case errors.Is(err, comicvine.ErrKey):
		apiError(w, http.StatusBadGateway, "ComicVine didn't accept the API key.")
	case errors.Is(err, comicvine.ErrLimit):
		apiError(w, http.StatusTooManyRequests, "ComicVine's lookups for this hour are used up. Try again within the hour.")
	case errors.Is(err, errVine):
		log.Printf("review api: %v", err)
		apiError(w, http.StatusBadGateway, "Couldn't reach ComicVine. Try again.")
	case errors.Is(err, match.ErrDataFile):
		log.Printf("review api: %v", err)
		apiError(w, http.StatusPreconditionFailed, "LCS can't read the matching data file, so nothing was changed. If it's on a drive, connect the drive, or choose the file again.")
	case errors.Is(err, match.ErrOffline):
		apiError(w, http.StatusConflict, "The series' folder is offline.")
	case errors.Is(err, ErrAlreadyConfirmed):
		apiError(w, http.StatusConflict, "already confirmed")
	case errors.Is(err, ErrNoVolume), errors.Is(err, ErrBadSource), errors.Is(err, ErrNoIssueMatches),
		errors.Is(err, ErrNoNumber), errors.Is(err, ErrNotInVolume), errors.Is(err, ErrRepinTarget):
		apiError(w, http.StatusBadRequest, err.Error())
	default:
		log.Printf("review api: %v", err)
		apiError(w, http.StatusInternalServerError, "internal error")
	}
}

// matchingOn writes the 412 and returns false when matching is disabled.
func (a *Admin) matchingOn(w http.ResponseWriter) bool {
	if a.matcher() == nil && a.Vine == nil && a.dataFile().Problem != "" {
		apiError(w, http.StatusPreconditionFailed, a.dataFile().sentence())
		return false
	}
	if a.matcher() == nil && a.Vine == nil {
		apiError(w, http.StatusPreconditionFailed, "matching is disabled: add a ComicVine API key or set localcv_db_path or gcd_db_path")
		return false
	}
	return true
}

// dataFileOn writes the 412 and returns false without a matching data file, for
// what a ComicVine key alone can't do. There a.matcher() is nil, and using it in a
// goroutine ends the server.
func (a *Admin) dataFileOn(w http.ResponseWriter) bool {
	if a.matcher() != nil {
		return true
	}
	if a.dataFile().Problem != "" {
		apiError(w, http.StatusPreconditionFailed, a.dataFile().sentence())
		return false
	}
	apiError(w, http.StatusPreconditionFailed, "This needs a matching data file (localcv_db_path). With a ComicVine key alone, LCS looks new series up by itself.")
	return false
}

func (a *Admin) apiReviewList(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	if a.matcher() == nil {
		a.vineReviewList(w)
		return
	}
	queue, err := a.Store.ListReviewQueue(store.ReviewStates...)
	if err != nil {
		apiFail(w, err)
		return
	}
	// One pass per state: the first matched issue of each series is the cheap
	// way to a guess (volume name, publisher, cover) without a dump scan.
	firsts := map[string]store.FirstMatchedIssue{}
	for _, st := range store.ReviewStates {
		m, err := a.Store.ListFirstMatchedIssuesByState(st)
		if err != nil {
			apiFail(w, err)
			return
		}
		for k, v := range m {
			firsts[k] = v
		}
	}
	inside, err := a.annuals()
	if err != nil {
		apiFail(w, err)
		return
	}
	items := make([]ReviewItem, 0, len(queue))
	for _, m := range queue {
		it := ReviewItem{SeriesID: m.SeriesID, State: m.State, LocalCoverURL: "/library/" + m.SeriesID + "/cover", annual: inside(m.SeriesID)}
		if s, err := a.Store.GetSeries(m.SeriesID); err == nil {
			it.Name = s.Name
			if it.Reason, err = enrichment.MixedReason(a.Store, s); err != nil {
				log.Printf("match: %s: %v", s.ID, err)
			}
		}
		if m.State != store.MatchStateCollection {
			a.fillGuess(&it, m, firsts[m.SeriesID])
			it.Likely = a.dataLikely(it, m)
			it.GuessURL = volumeURL(it.GuessSource, it.GuessVolumeID)
		}
		items = append(items, it)
	}
	out := map[string]any{"count": len(items), "items": items}
	if err := a.reviewExtras(out); err != nil {
		apiFail(w, err)
		return
	}
	apiJSON(w, out)
}

// fillGuess resolves the series' chosen volume (or, absent one, its first
// matched issue's volume) into display fields. Lookup failures leave the guess
// empty rather than failing the whole list.
func (a *Admin) fillGuess(it *ReviewItem, m store.SeriesMatch, fm store.FirstMatchedIssue) {
	if fm.UpstreamID != "" {
		if iss, err := a.matcher().LookupIssue(fm.Source, fm.UpstreamID); err == nil {
			vid := strconv.FormatInt(iss.VolumeID, 10)
			if m.VolumeID == "" || (m.VolumeID == vid && m.Source == fm.Source) {
				it.GuessVolumeID, it.GuessSource = vid, fm.Source
				it.GuessName, it.GuessPublisher = iss.VolumeName, iss.Publisher
				it.GuessYear, it.GuessIssueCount = iss.VolumeStartYear, iss.VolumeIssueCount
				it.GuessCoverURL = match.MediumCover(iss.ImageURL)
				it.GuessAlsoNamed = enrichment.Alias(parse.ParseFolder(it.Name).Series, iss.VolumeName, iss.VolumeAliases)
				return
			}
		}
	}
	if m.VolumeID == "" {
		return
	}
	v, err := a.matcher().LookupVolume(m.Source, m.VolumeID)
	if err != nil {
		return
	}
	it.GuessVolumeID, it.GuessSource = m.VolumeID, m.Source
	it.GuessName, it.GuessPublisher, it.GuessYear = v.Name, v.Publisher, v.StartYear
	it.GuessIssueCount = v.IssueCount
	it.GuessAlsoNamed = enrichment.Alias(parse.ParseFolder(it.Name).Series, v.Name, v.Aliases)
	it.GuessCoverURL = a.matcher().VolumeCoverURL(m.Source, m.VolumeID)
}

func (a *Admin) apiReviewSearch(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	hits := []VolumeHit{}
	answer := func(hits []VolumeHit) {
		a.tellFor(r.URL.Query().Get("series"), hits, time.Now().Add(fitsTime))
		apiJSON(w, hits)
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	// Without a series the answers keep the order they were found in.
	var want *enrichment.Wanted
	if id := r.URL.Query().Get("series"); id != "" {
		if s, err := a.Store.GetSeries(id); err == nil {
			if x, err := enrichment.WantedFor(a.Store, s); err == nil {
				x.Name = q
				want = &x
			}
		}
	}
	if volume, issue, ok := comicvine.ParseAddress(q); ok {
		h, err := a.addressed(volume, issue)
		if err != nil {
			apiFail(w, err)
			return
		}
		if h != nil && r.URL.Query().Get("online") == "" {
			hits = append(hits, *h)
		}
		answer(hits)
		return
	}
	if r.URL.Query().Get("online") == "only" {
		more, err := a.onlineSearch(q, want)
		if err != nil {
			apiFail(w, err)
			return
		}
		answer(append(hits, more...))
		return
	}
	if a.matcher() == nil {
		found, err := a.vineHits(q, want)
		if err != nil {
			apiFail(w, err)
			return
		}
		answer(append(hits, found...))
		return
	}
	if q != "" {
		found, meanings, err := a.dataSearch(q, want)
		if err != nil {
			apiFail(w, err)
			return
		}
		for _, h := range found {
			hits = append(hits, a.dataHit(h.Source, h.Volume))
		}
		if len(meanings) > 0 {
			likeliestFirst(meanings, hits)
		}
	}
	answer(hits)
}

// dataSearch looks volumes up in the matching data for a person, the likeliest first,
// and says what the search can mean: also a name with a year or a publisher beside it.
// want is the series it's for, or nil.
func (a *Admin) dataSearch(q string, want *enrichment.Wanted) ([]match.SearchHit, []enrichment.Wanted, error) {
	meanings := enrichment.Typed(q, want)
	fit := func(v localcv.Volume) int {
		m, _ := match.Meant(q, v)
		w := enrichment.Wanted{}
		if want != nil {
			w = *want
		}
		w.Name = m.Name
		if m.Year != 0 {
			w.Year, w.YearNamed = m.Year, true
		}
		return w.Fit(enrichment.Facts{Name: v.Name, Year: atoiYear(v.StartYear), Issues: v.IssueCount, Publisher: v.Publisher, Aliases: v.Aliases})
	}
	found, err := a.matcher().SearchVolumes(q, 25, fit)
	if err != nil {
		return nil, nil, err
	}
	for _, h := range found {
		m, _ := match.Meant(q, h.Volume)
		if m.Name == q || slices.ContainsFunc(meanings, func(w enrichment.Wanted) bool { return w.Name == m.Name && (m.Year == 0 || w.Year == m.Year) }) {
			continue
		}
		w := enrichment.Wanted{Name: m.Name, Year: m.Year, YearNamed: m.Year != 0}
		if want != nil {
			w.Issues = want.Issues
			if w.Year == 0 {
				w.Year, w.YearNamed = want.Year, want.YearNamed
			}
		}
		meanings = append(meanings, w)
	}
	return found, meanings, nil
}

func atoiYear(s string) int {
	y, _ := strconv.Atoi(s)
	return y
}

func (a *Admin) apiReviewConfirm(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	confirm := a.confirm
	if a.matcher() == nil {
		confirm = a.vineConfirm
	}
	if err := a.noted(r.PathValue("id"), func() error { return confirm(r.PathValue("id")) }); err != nil {
		apiFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Admin) apiReviewVolume(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	var body struct {
		Source   string `json:"source"`
		VolumeID string `json:"volume_id"`
		// Replace lets the pick take the place of a confirmed match.
		Replace bool `json:"replace"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.VolumeID == "" {
		apiError(w, http.StatusBadRequest, "source and volume_id required")
		return
	}
	if body.Source == "" {
		body.Source = store.SourceComicVine
	}
	pick := a.pick
	if a.matcher() == nil {
		pick = a.vinePick
	}
	if err := a.noted(r.PathValue("id"), func() error {
		return pick(r.Context(), r.PathValue("id"), body.Source, body.VolumeID, body.Replace)
	}); err != nil {
		apiFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pickTook is ErrNoVolume unless the series is now matched to the picked
// volume with at least one issue: the files' hashes can outvote a pick, and a
// GCD pick is recorded even when none of its issues fit.
func (a *Admin) pickTook(id, source, vol string) error {
	m, err := a.Store.GetSeriesMatch(id)
	if err != nil {
		return err
	}
	ims, err := a.Store.ListIssueMatchesForSeries(id)
	if err != nil {
		return err
	}
	if m.Source != source || m.VolumeID != vol || len(ims) == 0 {
		return fmt.Errorf("cannot match %s to %s %s: %w", id, source, vol, ErrNoVolume)
	}
	return nil
}

// apiReviewDontMatch leaves the series without a match and out of the queue.
func (a *Admin) apiReviewDontMatch(w http.ResponseWriter, r *http.Request) {
	a.takeOff(w, r, a.noMatch, func(id string) error { return a.Vine.NoMatch(id) })
}

// apiReviewReset takes the match off and puts the series back in the queue: an
// undo for a pick on a series that had no match before.
func (a *Admin) apiReviewReset(w http.ResponseWriter, r *http.Request) {
	a.takeOff(w, r, a.resetMatch, func(id string) error { return a.Vine.Reset(id) })
}

func (a *Admin) takeOff(w http.ResponseWriter, r *http.Request, withData, withKey func(id string) error) {
	if !a.matchingOn(w) {
		return
	}
	do := withData
	if a.matcher() == nil {
		do = withKey
	}
	if err := a.noted(r.PathValue("id"), func() error { return do(r.PathValue("id")) }); err != nil {
		apiFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

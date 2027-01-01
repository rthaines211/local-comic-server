package enrichment

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// VineClient is the subset of the ComicVine client the worker needs;
// faked in tests.
type VineClient interface {
	SearchVolumes(name string) ([]comicvine.Volume, error)
	GetVolume(id int) (*comicvine.VolumeDetail, error)
	ListVolumeIssues(volumeID int) ([]comicvine.Issue, error)
	RefreshVolumeIssues(volumeID int) ([]comicvine.Issue, error)
	IssueVolume(issueID int) (int, error)
	GetIssue(issueID int) (*comicvine.IssueDetail, error)
	// These two only look at what was asked for before.
	SavedVolume(id int) *comicvine.Volume
	SavedIssues(volumeID int) []comicvine.Issue
	Available(comicvine.Kind) int
	FreeAt(k comicvine.Kind, n int) time.Time
}

// Candidate is one review-queue entry, stored as JSON in
// enrichment_state.candidates and returned by GET /enrichment/pending.
type Candidate struct {
	VolumeID   int    `json:"volume_id"`
	Name       string `json:"name"`
	StartYear  int    `json:"start_year"`
	Publisher  string `json:"publisher"`
	IssueCount int    `json:"issue_count"`
	CoverURL   string `json:"cover_url"`
	Snippet    string `json:"description_snippet"`
	// Aliases are the volume's other names.
	Aliases []string `json:"aliases,omitempty"`
}

// Worker drains queued enrichment_state rows one at a time. All state
// lives in SQLite, so restarts resume cleanly. Kick() wakes it early
// (after a confirmed review); otherwise it polls every 5 minutes, which
// also picks up series added by later scans.
type Worker struct {
	Store  *store.Store
	Client VineClient
	// Reading is whether comics are being read for their details just now. The
	// ones still to come may say what a series is, so it waits for them. Set it
	// before Start; nil is never.
	Reading func() bool
	// Pages is how many pages a comic has, 0 when it can't be told. Set it before
	// Start; without it no series is taken for single issues (Wanted.Singles).
	Pages func(s *store.Series, i store.Issue) int
	// Rival, when set, is whether a matching data file takes the series for another
	// volume: then a person is asked. Found is called once a series has its details.
	Rival func(seriesID string, volumeID int) bool
	Found func(seriesID string)
	// FromFile, when set, is whether a matching data file is in use. It says who made
	// each issue, so then ComicVine isn't asked about the issues one by one. Stories
	// is called when ComicVine said that comics are part of some.
	FromFile func() bool
	Stories  func()
	// Metron, when set, fills in the issues that ComicVine says nothing about. Set it
	// before Start.
	Metron   MetronClient
	gaps     gaps
	inside   map[int]bool // the volumes lookInside asked about
	writes   sync.Mutex   // one match is saved at a time: the worker's or a person's
	problem  atomic.Pointer[error]
	wakes    atomic.Int64 // unix ms of the next look for work; 0 while working
	free     atomic.Int64 // unix ms when requests go again that LCS held back by its own count
	kick     chan struct{}
	stop     chan struct{}
	stopOnce sync.Once
}

func NewWorker(st *store.Store, c VineClient) *Worker {
	return &Worker{Store: st, Client: c, kick: make(chan struct{}, 1), stop: make(chan struct{})}
}

// peopleReserve is how many of the hour's requests of each kind the worker leaves for a
// person's searches and picks.
const peopleReserve = 20

// pollEvery is how often an idle worker looks for work.
const pollEvery = 5 * time.Minute

func (w *Worker) Start() {
	// A restart is how a new key arrives, so what the old one failed on is
	// worth another try.
	if err := w.Store.ResetEnrichmentAttempts(); err != nil {
		log.Printf("enrichment: %v", err)
	}
	if err := w.Store.RequeueTypedSeries(); err != nil {
		log.Printf("enrichment: %v", err)
	}
	if err := w.fixExtras(); err != nil {
		log.Printf("enrichment: %v", err)
	}
	if err := w.fixParagraphs(); err != nil {
		log.Printf("enrichment: %v", err)
	}
	go func() {
		for {
			did, err := w.processOne()
			if err != nil {
				log.Printf("enrichment: %v", err)
			}
			if did {
				continue
			}
			w.wakes.Store(time.Now().Add(pollEvery).UnixMilli())
			select {
			case <-w.kick:
			case <-time.After(pollEvery):
			case <-w.stop:
				return
			}
			w.wakes.Store(0)
		}
	}()
}

func (w *Worker) Kick() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// Problem is why ComicVine isn't answering: comicvine.ErrKey, ErrLimit or
// another error from the last request. comicvine.ErrSpent when it answered, and
// the worker waits because the hour's requests but those for people are used up.
// nil otherwise.
func (w *Worker) Problem() error {
	if p := w.problem.Load(); p != nil && *p != nil {
		return *p
	}
	if time.Now().UnixMilli() < w.free.Load() {
		return comicvine.ErrSpent
	}
	return nil
}

// ProblemCode is a Problem as the API says it: "key" (ComicVine refused the API
// key), "limit" (the hour's requests are used up), "down" or "".
func ProblemCode(problem error) string {
	switch {
	case errors.Is(problem, comicvine.ErrKey):
		return "key"
	case errors.Is(problem, comicvine.ErrLimit):
		return "limit"
	case errors.Is(problem, comicvine.ErrDown):
		return "down"
	}
	return ""
}

// Progress is how far looking the library up has come.
type Progress struct {
	Total   int // series in the library
	Waiting int // of those, still to be looked up
	// ContinuesAt is when the worker, now waiting for more requests or for
	// ComicVine to answer, goes on: unix ms, 0 while it works or has nothing to do.
	ContinuesAt int64
}

func (w *Worker) Progress() (Progress, error) {
	total, waiting, due, err := w.Store.EnrichmentProgress()
	p := Progress{Total: total, Waiting: waiting}
	if wakes := w.wakes.Load(); err == nil && waiting > 0 && wakes > 0 {
		// It looks every pollEvery, and a series that failed isn't due at each.
		if late := max(due, w.free.Load()) - wakes; late > 0 {
			every := pollEvery.Milliseconds()
			wakes += (late + every - 1) / every * every
		}
		p.ContinuesAt = wakes
	}
	return p, err
}

func (w *Worker) note(err error) error {
	w.problem.Store(&err)
	return err
}

func (w *Worker) Stop() { w.stopOnce.Do(func() { close(w.stop) }) }

// processOne handles a single queued series. Returns true when it did
// work (caller should loop immediately), false when idle.
func (w *Worker) processOne() (bool, error) {
	now := time.Now().UnixMilli()
	state, err := w.Store.NextQueuedEnrichment(now, w.Reading != nil && w.Reading())
	if err != nil {
		return false, err
	}
	if state == nil {
		// Idle: sweep for series that don't have a state row yet
		// (covers startup and series added by later scans).
		added, err := w.Store.EnqueueMissingEnrichment()
		if err != nil {
			return false, err
		}
		again, err := w.Store.RequeueBooks(now)
		if err != nil {
			return false, err
		}
		if added+again > 0 {
			return true, nil
		}
		if did, err := w.lookAgain(); did || err != nil {
			return did, err
		}
		if did, err := w.refreshOne(now); did || err != nil {
			return did, err
		}
		if did, err := w.askMetron(time.UnixMilli(now)); did || err != nil {
			return did, err
		}
		if did, err := w.lookInside(); did || err != nil {
			return did, err
		}
		return w.askAboutIssues()
	}
	if state.ChosenVolumeID == 0 && w.room(comicvine.Searches) != nil {
		return false, nil
	}

	// Record the attempt before any fallible work so transient failures
	// are subject to back-off rather than spinning at full speed.
	if err := w.Store.RecordEnrichmentAttempt(state.SeriesID, now); err != nil {
		return true, err
	}

	had, err := w.saidBy(state.SeriesID)
	if err != nil {
		return true, err
	}
	err = w.lookUp(state)
	if err == nil {
		err = w.readMeanwhile(state.SeriesID, had)
	}
	if comicvine.Outage(err) {
		// It would be the same for every series, so wait instead of asking for
		// each, and don't let it count towards giving this one up.
		if ferr := w.Store.ForgiveEnrichmentAttempt(state, now); ferr != nil {
			log.Printf("enrichment: %v", ferr)
		}
		if spent(err) {
			// Only questions of one kind are used up, and the next series may
			// not need any.
			return w.room(comicvine.Searches) == nil, nil
		}
		return false, err
	}
	if err != nil {
		if gerr := w.Store.GiveUpEnrichment(state.SeriesID, err.Error()); gerr != nil {
			log.Printf("enrichment: %v", gerr)
		}
	}
	return true, err
}

// said is what a series' comics say of which one it is: ComicVine's numbers, and
// the name to look it up by, which is theirs when the folder is called "New".
type said struct {
	tags map[string]store.VineTag
	name string
}

func (w *Worker) saidBy(seriesID string) (s said, err error) {
	if s.tags, err = w.Store.ListVineTags(seriesID); err != nil {
		return s, err
	}
	series, err := w.Store.GetSeries(seriesID)
	if errors.Is(err, store.ErrNotFound) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	err = w.Store.NameFromFiles(series)
	s.name = series.Name
	return s, err
}

// readMeanwhile looks a series up once more when its comics were read while it
// was being looked up without what they say. Otherwise it waits in the Inbox:
// store.SaveFileDetails only takes it out if it was there already.
func (w *Worker) readMeanwhile(seriesID string, had said) error {
	have, err := w.saidBy(seriesID)
	if err != nil || had.name == have.name && maps.Equal(had.tags, have.tags) {
		return err
	}
	return w.Store.RequeueUnsure(seriesID)
}

// lookUp finds a queued series' volume and applies it, or stores the ones a
// person can choose from. On an error the series stays queued.
func (w *Worker) lookUp(state *store.EnrichmentState) error {
	series, err := w.Store.GetSeries(state.SeriesID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// Series was deleted; FK cascade usually removes the state row,
			// but mark it skipped just in case. If that row is also gone, treat as success.
			if serr := w.Store.SetEnrichmentStatus(state.SeriesID, "skipped"); serr != nil && !errors.Is(serr, store.ErrNotFound) {
				return serr
			}
			return nil
		}
		// Transient error — stay queued; back-off applies since attempt was recorded.
		return err
	}

	// A confirmed match already has its details, and one a person excluded is
	// to have none. Searching live would write an 'auto' guess over that.
	if m, err := w.Store.GetSeriesMatch(state.SeriesID); err == nil &&
		(m.State == store.MatchStateConfirmed || m.DontMatch) {
		return w.Store.SetEnrichmentStatus(state.SeriesID, "skipped")
	}

	if state.ChosenVolumeID != 0 {
		return w.apply(series, state.ChosenVolumeID, "confirmed")
	}

	tags, err := w.lookAtTags(series)
	if err != nil {
		return err
	}
	if tags.sure {
		return w.applyFound(series, tags.volumes[0])
	}
	if w.FromFile == nil || !w.FromFile() { // the file tells books apart itself
		if did, err := w.matchBooks(series); did || err != nil {
			return err
		}
	}

	want, err := WantedFor(w.Store, series)
	if err != nil {
		return err
	}
	known := knownOf(want)
	results, err := w.search(want.Name)
	if err != nil {
		return err
	}
	decided := Match(want, results)
	if !decided.Auto && w.areSingles(series, want, results) {
		want.Singles = true
		decided = Match(want, results)
	}
	d, err := w.weigh(tags, decided)
	if err != nil {
		return err
	}
	// Its comics, read since, may have another name for it than a folder "New".
	if now, err := WantedFor(w.Store, series); err != nil {
		return err
	} else if now.Name != want.Name {
		return w.lookUp(state)
	}
	if !w.stillQueued(series.ID) {
		return nil
	}
	if d.Auto && w.Rival != nil && w.Rival(series.ID, d.Volume.ID) {
		d = MatchDecision{Candidates: []comicvine.Volume{d.Volume}}
	}
	switch {
	case d.Auto:
		return w.applyFound(series, d.Volume.ID)
	case len(d.Candidates) == 0 && state.Status == "pending_review":
		return w.Store.SetEnrichmentStatus(series.ID, "pending_review") // what was found before is still worth a look
	case len(d.Candidates) == 0:
		return w.Store.SetEnrichmentStatus(series.ID, "unmatched")
	default:
		cands := make([]Candidate, 0, len(d.Candidates))
		for _, v := range d.Candidates {
			cands = append(cands, NewCandidate(v))
		}
		buf, err := json.Marshal(cands)
		if err != nil {
			return err
		}
		if err := w.Store.SetLookedFor(series.ID, known); err != nil {
			return err
		}
		return w.Store.SetEnrichmentCandidates(series.ID, string(buf))
	}
}

// search is the volumes ComicVine finds for a series' name. ComicVine takes "&"
// for a character like any other, and "2000AD" for one word, so when none has the
// name, it is asked for once more, written another way.
func (w *Worker) search(name string) ([]comicvine.Volume, error) {
	vols, err := w.Client.SearchVolumes(name)
	if w.note(err) != nil {
		return nil, err
	}
	others := parse.OtherSpellings(name)
	// ComicVine looks for words, so Dr. finds no Doctor.
	if len(others) == 0 || parse.InFull(name) == name && slices.ContainsFunc(vols, func(v comicvine.Volume) bool {
		return nameScore(name, v.Name) == scoreExactName || volumeFacts(v).aliased(name)
	}) {
		return vols, nil
	}
	if err := w.room(comicvine.Searches); err != nil {
		return nil, err
	}
	more, err := w.Client.SearchVolumes(others[0])
	if w.note(err) != nil {
		return nil, err
	}
	for _, v := range more {
		if !slices.ContainsFunc(vols, func(o comicvine.Volume) bool { return o.ID == v.ID }) {
			vols = append(vols, v)
		}
	}
	return vols, nil
}

const (
	// A single issue has fewer pages than bookPages; the thinnest books have more.
	bookPages = 80
	// singlesTries is how many comics are opened to tell.
	singlesTries = 3
)

// areSingles is whether the comics are single issues, when that matters: the
// books that collect a series are on ComicVine under its own name. It opens a
// few, because "Saga 01.cbz" can be either.
func (w *Worker) areSingles(s *store.Series, want Wanted, found []comicvine.Volume) bool {
	if w.Pages == nil || want.Collected || !slices.ContainsFunc(found, func(v comicvine.Volume) bool {
		return Books(v.Description) && nameScore(want.Name, v.Name) == scoreExactName
	}) {
		return false
	}
	issues, err := w.Store.ListIssues(s.ID)
	if err != nil {
		return false
	}
	k := kindsOf(s, issues)
	issues = slices.DeleteFunc(issues, func(i store.Issue) bool { return k.of[i.ID] != single })
	for _, i := range issues[:min(len(issues), singlesTries)] {
		if n := w.Pages(s, i); n < 1 || n >= bookPages {
			return false
		}
	}
	return len(issues) > 0
}

// rules goes up when Match got better at being sure, so that what waits in the
// Inbox is looked up once more.
const rules = 4

func knownOf(w Wanted) string {
	known := fmt.Sprintf("%d %+v", rules, w)
	// Without a language it's what older versions wrote, so that an update doesn't look
	// up every series once more.
	return strings.Replace(known, " Language:}", "}", 1)
}

// lookAgain looks up a series that waits in the Inbox when something is known of
// it that wasn't at the last look: more comics, a year, a publisher. It stays in
// the Inbox meanwhile. What a person put there (no last attempt) is theirs.
func (w *Worker) lookAgain() (bool, error) {
	if w.Reading != nil && w.Reading() {
		return false, nil
	}
	waiting, err := w.Store.ListLookedUpReview()
	if err != nil {
		return false, err
	}
	for _, st := range waiting {
		s, err := w.Store.GetSeries(st.SeriesID)
		if err != nil {
			continue
		}
		want, err := WantedFor(w.Store, s)
		if err != nil {
			return false, err
		}
		if knownOf(want) == st.LookedFor {
			continue
		}
		if w.room(comicvine.Searches) != nil {
			return false, nil
		}
		if err := w.lookUp(&st.EnrichmentState); comicvine.Outage(err) {
			if spent(err) {
				err = nil
			}
			return false, err
		} else if err != nil {
			log.Printf("enrichment: %s: %v", s.ID, err) // it's looked up again when more changes
		}
		return true, w.Store.SetLookedFor(s.ID, knownOf(want))
	}
	return false, nil
}

// NewCandidate is a volume as it's stored and offered.
func NewCandidate(v comicvine.Volume) Candidate {
	return Candidate{
		VolumeID:   v.ID,
		Name:       v.Name,
		StartYear:  v.StartYear,
		Publisher:  v.Publisher,
		IssueCount: v.CountOfIssues,
		CoverURL:   v.CoverURL,
		Snippet:    Snippet(v.Description, 200),
		Aliases:    v.Aliases,
	}
}

// stillQueued is false once a person decided about the series while the worker
// was asking ComicVine. One that is asked about again stays unmatched meanwhile,
// so that it stays in the Inbox, and one looked up again pending.
func (w *Worker) stillQueued(seriesID string) bool {
	st, err := w.Store.GetEnrichmentState(seriesID)
	return err == nil && (st.Status == "queued" || (st.Status == "unmatched" || st.Status == "pending_review") && st.LastAttemptAt > 0)
}

// applyFound is apply for a volume no person chose.
func (w *Worker) applyFound(series *store.Series, volumeID int) error {
	if err := w.room(comicvine.Volumes, comicvine.Lists); err != nil {
		return err
	}
	return w.apply(series, volumeID, "auto")
}

// apply fetches volume detail + issues and writes enrichment, then bumps
// the series updated_at so delta sync carries the new fields to the app.
// What someone typed about the series stays (store.UpsertSeriesEnrichment).
func (w *Worker) apply(series *store.Series, volumeID int, status string) error {
	vd, vines, err := w.fetch(volumeID)
	if err != nil {
		return err
	}
	w.writes.Lock()
	defer w.writes.Unlock()
	if !w.stillQueued(series.ID) {
		return nil
	}
	return w.Store.NoteMatch(series.ID, false, status == "auto", func() error { return w.save(series.ID, vd, vines, status) })
}

func (w *Worker) fetch(volumeID int) (*comicvine.VolumeDetail, []comicvine.Issue, error) {
	note := func(err error) error {
		if spent(err) { // nobody was asked
			return err
		}
		return w.note(err)
	}
	vd, err := w.Client.GetVolume(volumeID)
	if err != nil {
		return nil, nil, note(err)
	}
	vines, err := w.Client.ListVolumeIssues(volumeID)
	return vd, vines, note(err)
}

// save writes a volume's details to a series. Callers hold w.writes.
func (w *Worker) save(seriesID string, vd *comicvine.VolumeDetail, vines []comicvine.Issue, status string) error {
	creators := make([]store.Creator, 0, len(vd.Creators))
	for _, c := range vd.Creators {
		creators = append(creators, store.Creator{ID: c.ID, Name: c.Name, Role: c.Role})
	}
	creatorsJSON, err := json.Marshal(creators)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if err := w.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{
		SeriesID:    seriesID,
		VolumeID:    vd.ID,
		VolumeName:  vd.Name,
		Description: vd.Description,
		Publisher:   vd.Publisher,
		StartYear:   vd.StartYear,
		Creators:    string(creatorsJSON),
		Status:      status,
		EnrichedAt:  now,
	}); err != nil {
		return err
	}

	if _, _, err := w.saveIssues(seriesID, vd.Name, vines, false); err != nil {
		return err
	}
	if _, err := w.creditSeries(seriesID); err != nil {
		return err
	}

	if err := w.Store.SetEnrichmentStatus(seriesID, "enriched"); err != nil {
		return err
	}
	if err := w.Store.RenewMatch(seriesID, comicvine.Running(vines, time.UnixMilli(now)), time.UnixMilli(now)); err != nil {
		return err
	}
	// All of them: the series' name, publisher and start year are in each file.
	ids, err := w.Store.IssueIDsForSeries(seriesID)
	if err != nil {
		return err
	}
	w.toFiles(ids)
	if w.Found != nil {
		w.Found(seriesID)
	}
	return w.Store.TouchSeries(seriesID)
}

// Snippet is the beginning of a text, on one line.
func Snippet(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

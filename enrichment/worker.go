package enrichment

import (
	"encoding/json"
	"errors"
	"log"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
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
	Available(comicvine.Kind) int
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
	Reading  func() bool
	writes   sync.Mutex // one match is saved at a time: the worker's or a person's
	problem  atomic.Pointer[error]
	wakes    atomic.Int64 // unix ms of the next look for work; 0 while working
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
// another error from the last request, nil when it answered.
func (w *Worker) Problem() error {
	if p := w.problem.Load(); p != nil {
		return *p
	}
	return nil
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
		if late := due - wakes; late > 0 {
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
		if added > 0 {
			return true, nil
		}
		return w.refreshOne(now)
	}
	if state.ChosenVolumeID == 0 && w.room(comicvine.Searches) != nil {
		return false, nil
	}

	// Record the attempt before any fallible work so transient failures
	// are subject to back-off rather than spinning at full speed.
	if err := w.Store.RecordEnrichmentAttempt(state.SeriesID, now); err != nil {
		return true, err
	}

	tags, err := w.Store.ListVineTags(state.SeriesID)
	if err != nil {
		return true, err
	}
	err = w.lookUp(state)
	if err == nil {
		err = w.readMeanwhile(state.SeriesID, tags)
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
	return true, err
}

// readMeanwhile looks a series up once more when its comics' numbers were read
// while it was being looked up without them. Otherwise it waits in the Inbox:
// store.SaveFileDetails only takes it out if it was there already.
func (w *Worker) readMeanwhile(seriesID string, had map[string]store.VineTag) error {
	have, err := w.Store.ListVineTags(seriesID)
	if err != nil || maps.Equal(had, have) {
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

	want, err := WantedFor(w.Store, series)
	if err != nil {
		return err
	}
	results, err := w.Client.SearchVolumes(want.Name)
	if w.note(err) != nil {
		return err
	}
	d, err := w.weigh(tags, Match(want, results))
	if err != nil {
		return err
	}
	if !w.stillQueued(series.ID) {
		return nil
	}
	switch {
	case d.Auto:
		return w.applyFound(series, d.Volume.ID)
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
		return w.Store.SetEnrichmentCandidates(series.ID, string(buf))
	}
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
		Snippet:    snippet(v.Description, 200),
	}
}

// stillQueued is false once a person decided about the series while the worker
// was asking ComicVine. One that is asked about again stays unmatched meanwhile,
// so that it stays in the Inbox.
func (w *Worker) stillQueued(seriesID string) bool {
	st, err := w.Store.GetEnrichmentState(seriesID)
	return err == nil && (st.Status == "queued" || st.Status == "unmatched" && st.LastAttemptAt > 0)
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
	return w.save(series.ID, vd, vines, status)
}

func (w *Worker) fetch(volumeID int) (*comicvine.VolumeDetail, []comicvine.Issue, error) {
	vd, err := w.Client.GetVolume(volumeID)
	if err != nil {
		return nil, nil, w.note(err)
	}
	vines, err := w.Client.ListVolumeIssues(volumeID)
	return vd, vines, w.note(err)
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

	if err := w.Store.SetEnrichmentStatus(seriesID, "enriched"); err != nil {
		return err
	}
	if err := w.Store.RenewMatch(seriesID, comicvine.Running(vines, time.UnixMilli(now)), time.UnixMilli(now)); err != nil {
		return err
	}
	return w.Store.TouchSeries(seriesID)
}

func snippet(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

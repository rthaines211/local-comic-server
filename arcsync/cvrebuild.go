package arcsync

import (
	"log"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/store"
)

// maxArcDescriptionsPerRun caps how many ComicVine description fetches a
// single RunOnce makes, so an hourly rebuild never burns the whole API budget.
const maxArcDescriptionsPerRun = 25

// arcDescVersion tags ArcDescriptionPlainText's algorithm version. Bump it
// when the parsing logic changes materially (v2: section-aware synopsis
// extraction, dropping wiki boilerplate like "Creative Team"/"Collected
// Editions") so ArcsNeedingDescription re-derives already-fetched arcs from
// their ComicVine response — free, since GetStoryArc hits the disk cache
// for an id it has already fetched and never touches the API budget.
const arcDescVersion = 2

// CVRebuilder rebuilds the derived (source='comicvine') story arcs from the
// localcv dump's story_arc_credits and from what ComicVine said about single issues
// (store.VineArcCredits), on start, hourly, and when Kick says there is more.
// Independent of Worker/MylarURL.
type CVRebuilder struct {
	store     *store.Store
	mu        sync.Mutex        // one rebuild at a time, and for the next two
	cv        *localcv.DB       // nil without a matching data file
	descSrc   *comicvine.Client // optional; nil = description fetch off
	kick      chan struct{}
	stop      chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once
}

func NewCVRebuilder(st *store.Store, cv *localcv.DB) *CVRebuilder {
	return &CVRebuilder{store: st, cv: cv, kick: make(chan struct{}, 1), stop: make(chan struct{})}
}

// SetDescriptionSource enables fetching ComicVine story-arc descriptions
// after each rebuild. Pass nil to turn the feature back off.
func (r *CVRebuilder) SetDescriptionSource(c *comicvine.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.descSrc = c
}

// SetData gives it a matching data file that came later.
func (r *CVRebuilder) SetData(cv *localcv.DB) {
	r.mu.Lock()
	r.cv = cv
	r.mu.Unlock()
	r.Kick()
}

// kickWait is how long a rebuild waits for more of what made it due: issues are
// asked about one a second.
const kickWait = 30 * time.Second

// Kick has the arcs rebuilt soon.
func (r *CVRebuilder) Kick() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// Start does nothing when it runs already.
func (r *CVRebuilder) Start() {
	r.startOnce.Do(func() {
		go func() {
			r.RunOnce()
			t := time.NewTicker(time.Hour)
			defer t.Stop()
			for {
				select {
				case <-t.C:
				case <-r.kick:
					select {
					case <-time.After(kickWait):
					case <-r.stop:
						return
					}
				case <-r.stop:
					return
				}
				r.RunOnce()
			}
		}()
	})
}

func (r *CVRebuilder) Stop() { r.stopOnce.Do(func() { close(r.stop) }) }

// RunOnce rebuilds the comicvine-derived arcs from the current library and
// localcv dump. On error it logs and returns without touching story_arcs —
// RebuildComicVineArcs is transactional, so a failed rebuild just keeps the
// arcs from the last successful one.
func (r *CVRebuilder) RunOnce() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	in, err := r.credits()
	if err != nil {
		log.Printf("arcsync: comicvine arc rebuild: %v", err)
		return err
	}
	changed, err := r.store.RebuildComicVineArcs(in)
	if err != nil {
		log.Printf("arcsync: comicvine arc rebuild: %v", err)
		return err
	}
	log.Printf("arcsync: comicvine arcs rebuilt (%d changed)", changed)

	r.fetchArcDescriptions()
	return nil
}

// credits is which stories the library's issues are part of.
func (r *CVRebuilder) credits() ([]store.CVArcCredit, error) {
	if r.cv == nil {
		// What a file said before it went still counts.
		old, err := r.store.OldArcCredits()
		if err != nil {
			return nil, err
		}
		asked, err := r.store.VineArcCredits()
		return append(old, asked...), err
	}
	issueIDs, err := r.store.EnrichedCVIssueIDs()
	if err != nil {
		return nil, err
	}
	credits, err := r.cv.ArcCredits(issueIDs)
	if err != nil {
		return nil, err
	}
	in := make([]store.CVArcCredit, len(credits))
	for i, c := range credits {
		in[i] = store.CVArcCredit{CVIssueID: c.IssueID, ArcID: c.ArcID, ArcName: c.ArcName}
	}
	asked, err := r.store.VineArcCredits()
	return append(in, asked...), err
}

// fetchArcDescriptions fills in plain-text ComicVine descriptions for arcs
// that don't have one yet. Best-effort: a per-arc fetch error is logged and
// skipped (fetched_at stays 0, so it retries next hour); it never fails
// RunOnce or touches the arcs rebuilt above.
func (r *CVRebuilder) fetchArcDescriptions() {
	// Nothing else asks about arcs, and ComicVine counts those on their own.
	if r.descSrc == nil || r.descSrc.Available(comicvine.Arcs) <= 30 {
		return
	}
	targets, err := r.store.ArcsNeedingDescription(maxArcDescriptionsPerRun, arcDescVersion)
	if err != nil {
		log.Printf("arcsync: arc descriptions: %v", err)
		return
	}
	fetched := 0
	for _, target := range targets {
		sa, err := r.descSrc.GetStoryArc(target.CVArcID)
		if err != nil {
			log.Printf("arcsync: arc description fetch failed for %s: %v", target.ArcID, err)
			if comicvine.Outage(err) {
				break // the rest would get the same answer
			}
			continue
		}
		text := comicvine.ArcDescriptionPlainText(sa.Description, sa.Deck)
		if err := r.store.SetArcDescription(target.ArcID, text, time.Now().UnixMilli(), arcDescVersion); err != nil {
			log.Printf("arcsync: arc description fetch failed for %s: %v", target.ArcID, err)
			continue
		}
		fetched++
	}
	log.Printf("arcsync: arc descriptions fetched (%d)", fetched)
}

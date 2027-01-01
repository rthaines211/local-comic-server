package match

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/match/gcd"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/metron"
	"github.com/rthaines211/gutter-server/store"
)

// MethodFirstPageMD5 records how a match was reached, so the console can show
// provenance and Phase 1B can tell its own matches apart from these.
const MethodFirstPageMD5 = "first_page_md5"

// MethodVolumeNumber records an issue bound by its number inside an
// already-pinned volume, rather than by an exact first-page hash.
const MethodVolumeNumber = "volume_number"

// MethodNameYear marks a series whose volume was pinned by exact folder name
// and start year because nothing in it hashed, then bound by issue number.
// The issue rows under it carry MethodVolumeNumber as usual.
const MethodNameYear = "name_year"

// MethodFileTag is MethodNameYear for a volume that the ComicVine numbers which
// tagging apps left in the comics are in, whatever the folder is called.
const MethodFileTag = "file_tag"

// MethodHumanVolume marks a series whose volume a human chose in the console
// for a folder nothing had matched; its issues were then bound by number.
const MethodHumanVolume = "human_volume"

// MethodLiveVolumeNumber is MethodVolumeNumber resolved against the live
// ComicVine API instead of the offline dump, whose hash and issue data end
// at Feb 2026 — the only path for comics newer than that.
const MethodLiveVolumeNumber = "live_volume_number"

// MethodMetronVolumeNumber is a number-bind against Metron's issue list for
// the series with the matching ComicVine cross-reference id — the fallback
// for issues neither the dump nor live ComicVine could bind.
const MethodMetronVolumeNumber = "metron_volume_number"

type Runner struct {
	st      *store.Store
	cv      *localcv.DB
	live    *comicvine.Client // nil = offline only
	metron  *metron.Client    // nil = no fallback
	rootsMu sync.RWMutex
	roots   []string
	nowMs   func() int64

	gcd *gcd.DB // nil = GCD pass off

	oneMu    sync.Mutex // held while one series is matched or decided about
	atMu     sync.Mutex // guards the next two
	at       func()     // stops the matching of the series a run is at
	deciding int        // people waiting or at it

	// Volume indexes by canonical name, one per dump, built on first use and
	// dropped at the start of each Run so a replaced dump is picked up.
	// Guarded by volsMu: the console can search while a run goes.
	volsMu  sync.Mutex
	cvVols  *volumeIndex
	gcdVols *volumeIndex
}

type volumeIndex struct {
	all []localcv.Volume
	// byKey has each volume under its CanonicalKey, and under its JoinedKey where
	// that is another.
	byKey map[string][]localcv.Volume
	// byAlias has the volumes under the keys of their other names.
	byAlias map[string][]localcv.Volume
}

// alsoNamed returns the volumes that have a name among their others only.
func (x *volumeIndex) alsoNamed(name string) []localcv.Volume {
	key, joined := parse.CanonicalKey(name), parse.JoinedKey(name)
	var out []localcv.Volume
	for _, v := range append(slices.Clone(x.byAlias[key]), x.byAlias[joined]...) {
		if !sameTitle(v.Name, name) && !slices.ContainsFunc(out, func(o localcv.Volume) bool { return o.VolumeID == v.VolumeID }) {
			out = append(out, v)
		}
	}
	return out
}

// named returns the volumes of a name, "Batman & Robin" also for "Batman and Robin".
func (x *volumeIndex) named(name string) []localcv.Volume {
	key, joined := parse.CanonicalKey(name), parse.JoinedKey(name)
	out := x.byKey[key]
	if joined == key {
		return out
	}
	out = slices.Clone(out)
	for _, v := range x.byKey[joined] {
		if !slices.ContainsFunc(out, func(o localcv.Volume) bool { return o.VolumeID == v.VolumeID }) {
			out = append(out, v)
		}
	}
	return out
}

// VolumesNamed returns the volumes of a name in one dump.
func (r *Runner) VolumesNamed(source, name string) ([]localcv.Volume, error) {
	idx, err := r.volumes(source)
	if err != nil {
		return nil, err
	}
	return idx.named(name), nil
}

// volumes returns the canonical-name index for one dump, building it on
// first use. GCD returns an empty index when not configured.
func (r *Runner) volumes(source string) (*volumeIndex, error) {
	r.volsMu.Lock()
	defer r.volsMu.Unlock()
	slot := &r.cvVols
	if source == store.SourceGCD {
		slot = &r.gcdVols
	}
	if *slot != nil {
		return *slot, nil
	}
	var all []localcv.Volume
	var err error
	switch source {
	case store.SourceGCD:
		if r.gcd != nil {
			all, err = r.gcd.AllSeries()
		}
	default:
		all, err = r.cv.AllVolumes()
	}
	if err != nil {
		return nil, err
	}
	idx := &volumeIndex{all: all, byKey: make(map[string][]localcv.Volume, len(all)), byAlias: map[string][]localcv.Volume{}}
	for _, v := range all {
		k := parse.CanonicalKey(v.Name)
		idx.byKey[k] = append(idx.byKey[k], v)
		if joined := parse.JoinedKey(v.Name); joined != k {
			idx.byKey[joined] = append(idx.byKey[joined], v)
		}
		for _, a := range v.Aliases {
			k, joined := parse.CanonicalKey(a), parse.JoinedKey(a)
			if k == "" {
				continue
			}
			idx.byAlias[k] = append(idx.byAlias[k], v)
			if joined != k {
				idx.byAlias[joined] = append(idx.byAlias[joined], v)
			}
		}
	}
	*slot = idx
	return idx, nil
}

// issuesFor lists a volume's (ComicVine) or series' (GCD) issues.
func (r *Runner) issuesFor(source string, id int64) ([]localcv.Issue, error) {
	if source == store.SourceGCD {
		if r.gcd == nil {
			return nil, gcd.ErrNotFound
		}
		return r.gcd.IssuesBySeries(id)
	}
	return r.cv.IssuesByVolume(id)
}

// IssuesIn lists a ComicVine volume's issues.
func (r *Runner) IssuesIn(volumeID int64) ([]localcv.Issue, error) {
	return r.issuesFor(store.SourceComicVine, volumeID)
}

// DetailsOf is what a comic gets that is this ComicVine issue.
func (r *Runner) DetailsOf(id int) (store.IssueEnrichment, error) {
	iss, err := r.cv.IssueByID(int64(id))
	if err != nil {
		return store.IssueEnrichment{}, err
	}
	title := iss.IssueName
	if iss.VolumeIssueCount == 1 { // a book, which is called what its volume is
		title = iss.VolumeName
	}
	return store.IssueEnrichment{VineID: id, Title: title, Summary: iss.Description, CoverDate: iss.CoverDate,
		Characters: charactersJSON(iss.CharacterNames), Creators: convertCredits(iss.PersonCredits)}, nil
}

// NumbersIn lists the numbers of a volume's issues.
func (r *Runner) NumbersIn(source, volumeID string) ([]string, error) {
	id, err := strconv.ParseInt(volumeID, 10, 64)
	if err != nil {
		return nil, nil
	}
	issues, err := r.issuesFor(source, id)
	numbers := make([]string, len(issues))
	for i, iss := range issues {
		numbers[i] = iss.IssueNumber
	}
	return numbers, err
}

// SearchHit is a console search result: a volume and which dump it is from.
type SearchHit struct {
	localcv.Volume
	Source string
}

// withoutArticle leaves out the article a search begins or ends with, which
// CanonicalKey leaves out of a volume's name. A search for just "The" keeps it.
func withoutArticle(words []string) []string {
	article := func(w string) bool {
		return strings.EqualFold(w, "the") || strings.EqualFold(w, "a") || strings.EqualFold(w, "an")
	}
	if len(words) > 1 && article(words[0]) {
		words = words[1:]
	}
	if n := len(words) - 1; n > 0 && strings.EqualFold(words[n], "the") {
		words = words[:n]
	}
	return words
}

// Meaning is what a search says of one volume it found.
type Meaning struct {
	Name string // q without the words that are the volume's year or publisher
	Year int    // the year in q, when that isn't part of the name
}

// Meant is what q, a person's search, means if v is what they look for: its name or
// another it has holds every word, but for the year it began, give or take one, and its
// publisher, which people put beside a name ("Saga 2012", "Image Saga"). ok is false
// when it can't be v.
func Meant(q string, v localcv.Volume) (m Meaning, ok bool) { return newSearch(q).meant(v) }

type searchWord struct {
	text, key string
	year      int
}

// volumeSearch is a search taken apart, to hold beside many volumes.
type volumeSearch struct {
	q     string
	words []searchWord
	// "&" is left out of the keys, and "and" finds it too.
	joined []string
}

func newSearch(q string) volumeSearch {
	split := func(q string) (words []searchWord) {
		q = parse.InFull(parse.ArticleFirst(strings.TrimSpace(q)))
		for _, w := range withoutArticle(strings.Fields(q)) {
			if k := parse.CanonicalKey(w); k != "" {
				sw := searchWord{text: w, key: k}
				if y, err := strconv.Atoi(k); err == nil && len(k) == 4 && y >= 1900 && y < 2100 {
					sw.year = y
				}
				words = append(words, sw)
			}
		}
		return words
	}
	s := volumeSearch{q: q, words: split(q)}
	for _, w := range split(parse.Joined(q)) {
		s.joined = append(s.joined, w.key)
	}
	return s
}

func (s volumeSearch) meant(v localcv.Volume) (Meaning, bool) {
	if len(s.words) == 0 {
		return Meaning{}, false
	}
	hasAll := func(k string) bool {
		return !slices.ContainsFunc(s.words, func(w searchWord) bool { return !strings.Contains(k, w.key) })
	}
	name, joined := parse.CanonicalKey(v.Name), parse.JoinedKey(v.Name)
	if hasAll(name) || slices.ContainsFunc(v.Aliases, func(a string) bool { return hasAll(parse.CanonicalKey(a)) }) ||
		!slices.ContainsFunc(s.joined, func(w string) bool { return !strings.Contains(joined, w) }) {
		return Meaning{Name: s.q}, true
	}
	var m Meaning
	var left []string
	began, _ := strconv.Atoi(v.StartYear)
	publisher := parse.CanonicalKey(v.Publisher)
	for _, w := range s.words {
		switch {
		case strings.Contains(name, w.key):
			left = append(left, w.text)
		case w.year != 0 && began != 0 && m.Year == 0 && w.year-began <= yearSlack && began-w.year <= yearSlack:
			m.Year = w.year
		case !strings.Contains(publisher, w.key):
			return Meaning{}, false
		}
	}
	m.Name = strings.Join(left, " ")
	return m, len(left) > 0
}

// SearchVolumes finds volumes in both dumps that q can mean (Meant), up to limit from each, ComicVine first, for the console's
// manual pin. fit says how well one fits what's looked for, and the best are
// kept; without it (nil) the newest are. A linear scan over ~250k names is a few
// milliseconds.
func (r *Runner) SearchVolumes(q string, limit int, fit func(localcv.Volume) int) ([]SearchHit, error) {
	search := newSearch(q)
	if len(search.words) == 0 {
		return nil, nil
	}
	var out []SearchHit
	for _, source := range []string{store.SourceComicVine, store.SourceGCD} {
		idx, err := r.volumes(source)
		if err != nil {
			return nil, err
		}
		var hits []localcv.Volume
		for _, v := range idx.all {
			if _, ok := search.meant(v); ok {
				hits = append(hits, v)
			}
		}
		sort.Slice(hits, func(i, j int) bool {
			if hits[i].StartYear != hits[j].StartYear {
				return hits[i].StartYear > hits[j].StartYear
			}
			return hits[i].Name < hits[j].Name
		})
		if fit != nil {
			fits := make(map[int64]int, len(hits))
			for _, v := range hits {
				fits[v.VolumeID] = fit(v)
			}
			sort.SliceStable(hits, func(i, j int) bool { return fits[hits[i].VolumeID] > fits[hits[j].VolumeID] })
		}
		if len(hits) > limit {
			hits = hits[:limit]
		}
		for _, v := range hits {
			out = append(out, SearchHit{Volume: v, Source: source})
		}
	}
	return out, nil
}

// SetLive enables live ComicVine lookups for issues the offline dump cannot
// match. The client is rate-limited and disk-cached, so re-runs are free.
func (r *Runner) SetLive(c *comicvine.Client) { r.live = c }

// SetMetron enables the Metron fallback for issues and series ComicVine
// cannot match. The client is rate-limited and disk-cached like the CV one.
func (r *Runner) SetMetron(c *metron.Client) { r.metron = c }

// SetGCD enables the Grand Comics Database pass for folders no ComicVine
// pass could pin, and GCD results in the console search.
func (r *Runner) SetGCD(db *gcd.DB) { r.gcd = db }

// HasGCD reports whether the GCD pass and search are configured.
func (r *Runner) HasGCD() bool { return r.gcd != nil }

// unmatchedIssue pairs an issue that missed a matching pass with its already
// parsed filename, so later passes don't have to reparse it.
type unmatchedIssue struct {
	iss  store.Issue
	file parse.File
	// other says that an issue of a date is of the other series in a folder of two of
	// one name (enrichment.OtherRun). nil: there is just one.
	other func(comic, date string) bool
}

func (u unmatchedIssue) isOther(date string) bool { return u.other != nil && u.other(u.iss.ID, date) }

// NewRunner takes the configured library roots so it can tell an unmounted
// drive from a renamed folder. See libraryGone.
func NewRunner(st *store.Store, cv *localcv.DB, roots []string, nowMs func() int64) *Runner {
	return &Runner{st: st, cv: cv, roots: roots, nowMs: nowMs}
}

// SetRoots tells it that a library folder was added or removed.
func (r *Runner) SetRoots(roots []string) {
	r.rootsMu.Lock()
	r.roots = roots
	r.rootsMu.Unlock()
}

type Result struct {
	// Filled are the comics of confirmed series that got their details.
	Filled []string       `json:"-"`
	Series int            `json:"series"`
	Issues int            `json:"issues"`
	States map[string]int `json:"states"`
	Errors int            `json:"errors"`
}

// Run matches every series that has no human decision recorded against it.
func (r *Runner) Run(ctx context.Context) (Result, error) { return r.RunSome(ctx, nil) }

// Decide keeps the matcher away from every series until done is called, for a
// person's decision: a run that was at that series would write its guess over it.
// It doesn't wait for a large folder: a run that is at one starts it again after.
func (r *Runner) Decide() (done func()) {
	r.atMu.Lock()
	r.deciding++
	if r.at != nil {
		r.at()
	}
	r.atMu.Unlock()
	r.oneMu.Lock()
	return func() {
		r.atMu.Lock()
		r.deciding--
		r.atMu.Unlock()
		r.oneMu.Unlock()
	}
}

// Alone runs do, which matches one series, when no person is deciding. It runs
// again when one came between.
func (r *Runner) Alone(ctx context.Context, do func(context.Context) error) error {
	for {
		again, err := r.alone(ctx, do)
		if !again || ctx.Err() != nil {
			return err
		}
	}
}

func (r *Runner) alone(ctx context.Context, do func(context.Context) error) (again bool, err error) {
	r.oneMu.Lock()
	defer r.oneMu.Unlock()
	r.atMu.Lock()
	if r.deciding > 0 {
		r.atMu.Unlock()
		runtime.Gosched()
		return true, nil
	}
	one, cancel := context.WithCancel(ctx)
	defer cancel()
	r.at = cancel
	r.atMu.Unlock()
	err = do(one)
	r.atMu.Lock()
	r.at = nil
	r.atMu.Unlock()
	return errors.Is(err, context.Canceled) && ctx.Err() == nil, err
}

// RunSome is Run for the series want says yes to, nil for all. It is asked with
// the match a series has, nil for none.
func (r *Runner) RunSome(ctx context.Context, want func(*store.Series, *store.SeriesMatch) bool) (Result, error) {
	res := Result{States: map[string]int{}}

	all, err := r.st.ListSeries()
	if err != nil {
		return res, err
	}
	r.DataChanged() // a dump may have been replaced since the last run

	for _, s := range all {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if store.FolderOffline(s.FolderPath) {
			continue
		}

		if err := r.Alone(ctx, func(ctx context.Context) error { return r.runOne(ctx, s, want, &res) }); err != nil {
			return res, err
		}
	}
	return res, nil
}

// DataChanged has the names of the volumes read again.
func (r *Runner) DataChanged() {
	r.volsMu.Lock()
	r.cvVols, r.gcdVols = nil, nil
	r.volsMu.Unlock()
}

// runOne is Run for one series. An error ends the run.
func (r *Runner) runOne(ctx context.Context, s store.Series, want func(*store.Series, *store.SeriesMatch) bool, res *Result) error {
	existing, err := r.st.GetSeriesMatch(s.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if want != nil && !want(&s, existing) {
		return nil
	}
	if existing != nil && (existing.DontMatch || existing.State == store.MatchStateConfirmed) {
		// Confirmed series are settled, but issues bought after
		// confirmation have no match row and the offline passes will
		// never see them again. Fill those from the live volume.
		if existing.State == store.MatchStateConfirmed && !existing.DontMatch {
			filled, err := r.fillAndApply(ctx, s)
			if errors.Is(err, context.Canceled) {
				return err
			}
			if err != nil {
				log.Printf("match: fill %s: %v", s.ID, err)
				res.Errors++
			}
			res.Issues += len(filled)
			res.Filled = append(res.Filled, filled...)
		}
		return nil
	}

	n, state, err := r.matchSeries(ctx, s, "", "")
	if err != nil {
		// A vanished path means the external drive went away. Stop the
		// whole run rather than marking every remaining series no_match.
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, context.Canceled) {
			return err
		}
		log.Printf("match: series %s: %v", s.ID, err)
		res.Errors++
		return nil
	}

	res.Series++
	res.Issues += n
	res.States[state]++
	return nil
}

// Rematch runs the passes for one series with the volume a human chose in
// the console, in the dump they chose it from: the folder is bound by number
// into that volume, then scored like any other. For a no_match folder this is
// the only way in — Reverify only rescores issue matches that already exist.
func (r *Runner) Rematch(ctx context.Context, seriesID, source, volumeID string) error {
	s, err := r.st.GetSeries(seriesID)
	if err != nil {
		return err
	}
	_, _, err = r.matchSeries(ctx, *s, source, volumeID)
	return err
}

// MatchSeries runs the unforced passes for one series: the auto pipeline's
// entry point for a new or changed folder.
func (r *Runner) MatchSeries(ctx context.Context, s store.Series) (int, string, error) {
	return r.matchSeries(ctx, s, "", "")
}

// AutoConfirmable is the only rule under which the pipeline confirms without
// a human: a first-page hash anchored the volume, nothing disagreed, and the
// folder is a single series. Name+year pins (the 5% the user corrects by
// hand) and collection folders always go to review.
func AutoConfirmable(m *store.SeriesMatch) bool {
	return m != nil &&
		m.State == store.MatchStateHighConfidence &&
		m.Method == MethodFirstPageMD5 &&
		(m.Penalties == "" || m.Penalties == "{}") &&
		m.VolumeID != ""
}

// recordParsedFormat stores what the filename says the file is: annual or
// single. Collections are left blank here; Verify supplies their format
// once matched.
func (r *Runner) recordParsedFormat(issueID string, f parse.File) error {
	switch {
	case f.IsCollection:
		return nil
	case f.Format == "annual":
		return r.st.SetIssueFormatIfBlank(issueID, "annual")
	default:
		return r.st.SetIssueFormatIfBlank(issueID, "single")
	}
}

// annualVolume reports whether folder and the volume chosen for it are both
// annuals, so its files can be bound by number like any other series'.
func (r *Runner) annualVolume(folder parse.Folder, source, volumeID string) bool {
	if !parse.IsAnnual(folder.Series) {
		return false
	}
	vol, err := r.LookupVolume(source, volumeID)
	return err == nil && parse.IsAnnual(vol.Name)
}

// matchSeries runs the passes for one series. forced, when set, is a volume
// id a human chose in forcedSource; it replaces the hash/name anchor.
func (r *Runner) matchSeries(ctx context.Context, s store.Series, forcedSource, forced string) (int, string, error) {
	if store.FolderOffline(s.FolderPath) {
		return 0, "", ErrOffline
	}
	issues, err := r.st.ListIssues(s.ID)
	if err != nil {
		return 0, "", err
	}
	if store.SomeOffline(s.FolderPath, issues) {
		return 0, "", ErrOffline
	}

	if err := r.st.NameFromFiles(&s); err != nil {
		return 0, "", err
	}
	folder, err := r.st.MatchFolder(&s)
	if err != nil {
		return 0, "", err
	}
	foreign := editionOf(r.st, &s, issues)
	title := seriesTitle(s, issues)
	other, err := enrichment.OtherRun(r.st, &s, issues)
	if err != nil {
		return 0, "", err
	}
	// The user picked "Batman Annual" for the folder "Batman Annual (2016)":
	// its files are that volume's issues, not strays from another one.
	ownAnnuals := forced != "" && r.annualVolume(folder, forcedSource, forced)
	stray := func(f parse.File) bool { return f.Format == "annual" && !ownAnnuals }

	var (
		matched     int
		stateVote   = map[string]int{}
		volumeVotes = map[string]int{}
		penalties   = map[string]string{}
		// Collection-folder detection: how many MD5 hits were collections.
		collectionHits int
	)

	var unmatched []unmatchedIssue

	for _, iss := range issues {
		if err := ctx.Err(); err != nil {
			return matched, "", err
		}

		file := fileOf(&s, iss, title)
		if err := r.recordParsedFormat(iss.ID, file); err != nil {
			return matched, "", err
		}

		// issues.filename is a bare basename; the folder comes from the issue
		// id, since a series can span twin folders (store.IssueDir).
		archivePath := filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename)

		sum, err := r.firstPage(iss.ID, archivePath)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && r.libraryGone() {
				// The drive is unmounted. Abort the batch — see libraryGone.
				return matched, "", err
			}
			// Either a stale or renamed DB row (the file moved but the library
			// is still mounted) or a corrupt/unreadable archive — 28 are
			// already known in this library. Count it as unmatched, keep going.
			// An annual binds only by hash (spec §2): it stays unbound and,
			// like an annual hit (Ruling B), casts no vote.
			if !stray(file) {
				stateVote[store.MatchStateNoMatch]++
				unmatched = append(unmatched, unmatchedIssue{iss, file, other})
			}
			continue
		}

		up, err := r.cv.IssueByFirstPageMD5(sum)
		// A hash resolving to an international reprint is the same pages under
		// the wrong volume — treat it as no hit and let pass 2 bind by number.
		if err == nil && metadata.ReprintPublisher(up.Publisher) {
			err = localcv.ErrNotFound
		}
		// A person picked another volume than the one this file's hash names:
		// theirs stands, and pass 2 binds the file into it by number. Not for a
		// trade, whose hash is the only thing that tells which book it is.
		if err == nil && forced != "" && forcedSource == store.SourceComicVine && !file.IsCollection &&
			!stray(file) && strconv.FormatInt(up.VolumeID, 10) != forced {
			err = localcv.ErrNotFound
		}
		if errors.Is(err, localcv.ErrNotFound) {
			if !stray(file) { // see above: annuals bind only by hash
				stateVote[store.MatchStateNoMatch]++
				unmatched = append(unmatched, unmatchedIssue{iss, file, other})
			}
			continue
		}
		if err != nil {
			return matched, "", err
		}

		v := Verify(folder, file, up)
		// Ruling B: ComicVine files annuals as their own volumes. An annual
		// still records its own issue_match (with its own Verify state) and
		// counts toward matched, but its state, penalties and volume vote
		// must NOT reach the folder's vote — not just the volume vote, since
		// dominantState goes ambiguous if any vote is ambiguous, so one
		// annual could still poison its parent series. See spec Annuals (#6).
		if !stray(file) {
			stateVote[v.State]++
			for k, msg := range v.Penalties {
				penalties[k] = msg
			}
			vol := strconv.FormatInt(up.VolumeID, 10)
			volumeVotes[vol]++
		}
		matched++
		if file.IsCollection {
			collectionHits++
			if err := r.st.SetIssueFormatIfBlank(iss.ID, v.Format); err != nil {
				return matched, "", err
			}
			// The scanner leaves number blank for trades (it strips "v01" as a
			// volume marker); without this the organizer skips them forever.
			if err := r.st.SetIssueNumberIfBlank(iss.ID, file.Number); err != nil {
				return matched, "", err
			}
		}

		if err := r.st.UpsertIssueMatch(store.IssueMatch{
			IssueID:    iss.ID,
			Source:     store.SourceComicVine,
			UpstreamID: strconv.FormatInt(up.IssueID, 10),
			State:      v.State,
			Confidence: 0,
			Method:     MethodFirstPageMD5,
		}); err != nil {
			return matched, "", err
		}
	}

	// Pass 2: bind by (volume, issue number) whatever pass 1 left unmatched,
	// once something has told us which volume this folder actually is.
	// Normally that anchor is an MD5 hit. With zero hits, the dump's volume
	// list is the fallback anchor: exact folder name, start year within
	// yearSlack, exactly one candidate — and it only sticks if issue numbers
	// then bind, so a wrong pin leaves the folder no_match just as before.
	// (The scene-release hash index covers ~3% of 2026 issues; the volume
	// and issue rows for those series are all present.)
	seriesMethod := MethodFirstPageMD5
	seriesSource := store.SourceComicVine
	// A human pinned this folder to a GCD series in the console. Every
	// ComicVine-side pass below is skipped for it: binding these files into a
	// ComicVine volume, or letting Metron place the folder, is precisely what
	// they overrode. Only the GCD pass at the bottom runs.
	forcedGCD := forced != "" && forcedSource == store.SourceGCD
	pinnedVolume, _ := majorityVolume(volumeVotes)
	switch {
	case forcedGCD:
		pinnedVolume = ""
	case forced != "":
		pinnedVolume, seriesMethod = forced, MethodHumanVolume
	case pinnedVolume == "" && len(unmatched) > 0:
		if pinnedVolume, err = r.pinByTags(s.ID, unmatched); err != nil {
			return matched, "", err
		}
		if pinnedVolume != "" {
			seriesMethod = MethodFileTag
		} else if pinnedVolume = r.pinByName(folder, foreign, unmatched, store.SourceComicVine); pinnedVolume != "" {
			seriesMethod = MethodNameYear
		} else if pinnedVolume = r.pinByAlias(folder, foreign, unmatched); pinnedVolume != "" {
			seriesMethod = MethodNameYear
		}
	}
	if pinnedVolume != "" && len(unmatched) > 0 {
		if vid, err := strconv.ParseInt(pinnedVolume, 10, 64); err == nil {
			upIssues, err := r.cv.IssuesByVolume(vid)
			if err != nil {
				return matched, "", err
			}
			// What the dump's volume list can't bind goes to the live
			// pass: the dump ends at Feb 2026, new issues live past it.
			states, bound, remaining, err := r.bindByNumber(ctx, folder, unmatched, upIssues, store.SourceComicVine, penalties)
			if err != nil {
				return matched, "", err
			}
			for st, n := range states {
				stateVote[st] += n
			}
			if bound > 0 {
				volumeVotes[pinnedVolume] += bound
			}
			matched += bound
			numbered := bound

			// A name or tag pin that bound nothing offline is a guess we don't
			// spend API budget on; the folder falls through to no_match.
			if (seriesMethod == MethodNameYear || seriesMethod == MethodFileTag) && bound == 0 {
				remaining = nil
				seriesMethod = MethodFirstPageMD5 // the pin didn't stick; don't record it
			}
			// A human's choice is not second-guessed: bind what the dump
			// can, let live/Metron try the rest, and record the method.
			// Pass 3: live ComicVine, same volume, same rule — bind by
			// number. Only runs with a pinned volume, like pass 2.
			liveStates, liveLeft, err := r.liveBind(ctx, folder, remaining, vid)
			if err != nil {
				return matched, "", err
			}
			for st, n := range liveStates {
				stateVote[st] += n
				matched += n
				numbered += n
			}
			// Pass 4: Metron, for what live ComicVine couldn't bind.
			for st, n := range r.metronBind(ctx, folder, liveLeft, vid) {
				stateVote[st] += n
				matched += n
				numbered += n
			}
			takeBackNoMatch(stateVote, numbered)
		}
	}

	// Metron fallback: a folder with zero volume votes is invisible to every
	// CV pass (nothing hashed, so nothing pins a volume). Let Metron's name
	// search place it — accepted only with a ComicVine cross-reference id. Never
	// after a human's pick: the search could answer it with another volume.
	if pv, _ := majorityVolume(volumeVotes); pv == "" && len(unmatched) > 0 && forced == "" {
		if states, cvid := r.metronSeriesFallback(ctx, folder, unmatched); cvid != "" {
			total := 0
			for st, n := range states {
				stateVote[st] += n
				volumeVotes[cvid] += n
				matched += n
				total += n
			}
			takeBackNoMatch(stateVote, total)
		}
	}

	// GCD pass: every ComicVine pass — hash, name pin, live, Metron — left
	// the folder with zero votes. Pin it in the Grand Comics Database by the
	// same name+year rules and bind by number; rows are tagged gcd and stay
	// GCD-keyed downstream (Apply reads GCD for them).
	//
	// A human's GCD choice is not a fallback but a replacement: it runs
	// whatever the ComicVine passes found (a folder whose files hashed to
	// some unrelated volume is exactly what the console reaches for GCD to
	// fix, so votes must not veto the pick), it drops every row those passes
	// wrote, and it rebinds every file in the folder — not just the leftovers
	// — so the folder's state is built from the human's series alone.
	if pv, _ := majorityVolume(volumeVotes); r.gcd != nil &&
		(forcedGCD || (forced == "" && pv == "" && len(unmatched) > 0)) {
		gid, method := forced, MethodHumanVolume
		if !forcedGCD {
			gid, method = r.pinByName(folder, foreign, unmatched, store.SourceGCD), MethodNameYear
		}
		if id, err := strconv.ParseInt(gid, 10, 64); gid != "" && err == nil {
			upIssues, err := r.gcd.IssuesBySeries(id)
			if err != nil {
				return matched, "", err
			}
			items := unmatched
			if forcedGCD {
				if err := r.st.DeleteIssueMatchesForSeries(s.ID); err != nil {
					return matched, "", err
				}
				items = make([]unmatchedIssue, 0, len(issues))
				for _, iss := range issues {
					if f := fileOf(&s, iss, title); !stray(f) {
						items = append(items, unmatchedIssue{iss, f, other})
					}
				}
				// The pass-1 penalties describe a volume that is no longer
				// this folder's; only the GCD binds' own may be recorded.
				penalties = map[string]string{}
			}
			states, bound, _, err := r.bindByNumber(ctx, folder, items, upIssues, store.SourceGCD, penalties)
			if err != nil {
				return matched, "", err
			}
			if bound > 0 || forcedGCD {
				seriesSource, seriesMethod = store.SourceGCD, method
				if forcedGCD {
					// A rebuild, not an adjustment: the folder's votes are
					// exactly what GCD bound, plus one no_match per file it
					// could not. bound == 0 still records the pick so the
					// console shows it; the state then falls to no_match.
					stateVote = map[string]int{}
					for st, n := range states {
						stateVote[st] = n
					}
					if missed := len(items) - bound; missed > 0 {
						stateVote[store.MatchStateNoMatch] = missed
					}
					volumeVotes = map[string]int{gid: bound}
					matched = bound
				} else {
					for st, n := range states {
						stateVote[st] += n
					}
					volumeVotes[gid] += bound
					matched += bound
					takeBackNoMatch(stateVote, bound)
				}
			}
		}
	}

	// Collection folder: every hit was a trade and each one pinned a different
	// volume — the dump files standalone trades as their own volumes, so no
	// folder-level volume exists. Keep the per-file matches, drop the folder
	// volume, and don't call the split a conflict. Compared against the
	// post-pass-2/3/4 total (matched), not just pass 1's count: anything bound
	// outside pass 1 means this folder isn't purely a collection of standalone
	// trades, so it should fall through to dominantState instead.
	//
	// One file per voted volume is the test, not VolumeIssueCount <= 1: a
	// multi-part trade set like "Green Lantern: The Sinestro Corps War" is one
	// ComicVine volume of 2, and requiring one-issue volumes left the Blackest
	// Night omnibus ambiguous over that single trade. Two volumes with one vote
	// each still can't be a folder-level series.
	// ponytail: a folder holding BOTH halves of such a set gives that volume 2
	// votes and falls through to dominantState. Revisit if one shows up.
	if collectionHits > 0 && collectionHits == matched && matched == len(volumeVotes) && len(volumeVotes) > 1 {
		penJSON, _ := json.Marshal(map[string]string{})
		if err := r.st.UpsertSeriesMatch(store.SeriesMatch{
			SeriesID:  s.ID,
			Source:    store.SourceComicVine,
			VolumeID:  "",
			State:     store.MatchStateCollection,
			Method:    MethodFirstPageMD5,
			Penalties: string(penJSON),
			UpdatedAt: r.nowMs(),
		}); err != nil {
			return matched, "", err
		}
		return matched, store.MatchStateCollection, nil
	}

	state := dominantState(stateVote)

	// The folder's volume is what most of its issues agree on. A split means
	// something is misfiled, which is exactly a human's job to look at.
	volumeID, split := majorityVolume(volumeVotes)
	if split != "" {
		penalties["volume"] = split
		state = store.MatchStateAmbiguous
	}

	if msg := r.yearOff(folder, seriesMethod, seriesSource, volumeID); msg != "" && state == store.MatchStateHighConfidence {
		penalties["year"] = msg
		state = store.MatchStateAmbiguous
	}

	penJSON, _ := json.Marshal(penalties)

	if err := r.st.UpsertSeriesMatch(store.SeriesMatch{
		SeriesID:   s.ID,
		Source:     seriesSource,
		VolumeID:   volumeID,
		State:      state,
		Confidence: 0,
		Method:     seriesMethod,
		Penalties:  string(penJSON),
		UpdatedAt:  r.nowMs(),
	}); err != nil {
		return matched, "", err
	}
	return matched, state, nil
}

// yearOff says that a volume found by its name alone began in another year than the
// folder names, "" when it didn't. A year beside it often is the same series, but
// often enough another of that name, so a person has a look.
func (r *Runner) yearOff(folder parse.Folder, method, source, volumeID string) string {
	if method != MethodNameYear || folder.Year == 0 || volumeID == "" {
		return ""
	}
	vol, err := r.LookupVolume(source, volumeID)
	if err != nil {
		return ""
	}
	if y, err := strconv.Atoi(vol.StartYear); err == nil && y != 0 && y != folder.Year {
		return fmt.Sprintf("local %d vs volume start %d", folder.Year, y)
	}
	return ""
}

// takeBackNoMatch takes back the no_match votes of issues that a later pass bound:
// pass 1 gave one to each it had no hash for. Those of the issues nothing bound
// stay, so a few bound ones can't speak for the whole series.
func takeBackNoMatch(votes map[string]int, bound int) {
	if votes[store.MatchStateNoMatch] -= bound; votes[store.MatchStateNoMatch] <= 0 {
		delete(votes, store.MatchStateNoMatch)
	}
}

// dominantState picks the series-level state from its issues' states.
// Ambiguity wins ties: one disagreeing issue is enough to warrant a look.
func dominantState(votes map[string]int) string {
	if len(votes) == 0 {
		return store.MatchStateNoMatch
	}
	if votes[store.MatchStateAmbiguous] > 0 {
		return store.MatchStateAmbiguous
	}
	best, bestN := store.MatchStateNoMatch, -1
	for _, s := range []string{
		store.MatchStateHighConfidence,
		store.MatchStateNoMatch,
	} {
		if votes[s] > bestN {
			best, bestN = s, votes[s]
		}
	}
	return best
}

// majorityVolume picks the volume the folder's issues mostly agree on, and
// describes the disagreement when there is more than one. Ties break on the
// numerically smallest id so a rerun over unchanged data gives the same answer.
func majorityVolume(votes map[string]int) (volumeID, split string) {
	if len(votes) == 0 {
		return "", ""
	}
	ids := make([]string, 0, len(votes))
	for id := range votes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if votes[ids[i]] != votes[ids[j]] {
			return votes[ids[i]] > votes[ids[j]]
		}
		a, _ := strconv.ParseInt(ids[i], 10, 64)
		b, _ := strconv.ParseInt(ids[j], 10, 64)
		return a < b
	})
	if len(ids) == 1 {
		return ids[0], ""
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("%s (%d)", id, votes[id])
	}
	return ids[0], fmt.Sprintf("issues resolve to %d volumes: %s",
		len(ids), strings.Join(parts, ", "))
}

// pinByName finds the one volume in a dump a zero-hit folder can only be.
// Names compare by CanonicalKey — "Barbara Gordon Breakout" is "Barbara
// Gordon: Breakout" on ComicVine, and folder names never carry the colon.
// Start year within yearSlack when both are known, an exact year beating a
// neighbor. Same-name, same-year survivors (an ongoing beside its trade) are
// told apart by the files: numbered singles pick the volume that has their
// numbers, trades pick the one-issue volume. Anything still ambiguous
// returns "".
//
// A folder of collections ignores the year when the name is unique: the
// folder names the collected material's year ("Avengers vs. X-Men Omnibus
// (2012)"), the dumps the print's (2022). Uniqueness is the whole guard.
//
// An edition in another language counts only when nothing else is left: it often
// has the folder's year when the original began a year earlier. foreign says that
// the comics are such an edition themselves, or that someone wants one.
func (r *Runner) pinByName(folder parse.Folder, foreign edition, items []unmatchedIssue, source string) string {
	if folder.Series == "" {
		return ""
	}
	idx, err := r.volumes(source)
	if err != nil {
		log.Printf("match: %s volume index: %v", source, err)
		return ""
	}
	cands := idx.named(folder.Series)
	if len(cands) == 1 && allCollections(items) {
		return strconv.FormatInt(cands[0].VolumeID, 10)
	}
	var pick []localcv.Volume
	exact := func(v localcv.Volume) bool {
		y, err := strconv.Atoi(v.StartYear)
		return err == nil && folder.Year != 0 && y == folder.Year
	}
	for _, v := range cands {
		if folder.Year != 0 {
			y, err := strconv.Atoi(v.StartYear)
			if err != nil || y == 0 {
				continue // a volume with no year can't be told apart from its namesakes
			}
			if d := folder.Year - y; d > yearSlack || d < -yearSlack {
				continue
			}
		}
		pick = append(pick, v)
	}
	if foreign.language != "" {
		own := slices.DeleteFunc(slices.Clone(pick), func(v localcv.Volume) bool { return metadata.LanguageOf(v.Publisher) != foreign.language })
		switch {
		case len(own) > 0 && (slices.ContainsFunc(own, exact) || !slices.ContainsFunc(pick, exact)):
			pick = own
		case foreign.in(cands, folder.Year):
			return "" // a person says which
		case !foreign.named:
			foreign = edition{}
		}
	}
	if !foreign.is() {
		reprint := func(v localcv.Volume) bool { return metadata.ReprintPublisher(v.Publisher) }
		if own := slices.DeleteFunc(slices.Clone(pick), reprint); len(own) > 0 {
			pick = own
		}
	}
	if same := slices.DeleteFunc(slices.Clone(pick), func(v localcv.Volume) bool { return !exact(v) }); len(same) == 1 {
		pick = same
	}
	if len(pick) > 1 {
		pick = r.tieBreakByFiles(pick, items, source)
	}
	// ponytail: two same-name volumes in the same year (an ongoing beside its
	// one-shot) with nothing in the files to separate them stay unpinned.
	if len(pick) != 1 {
		return ""
	}
	return strconv.FormatInt(pick[0].VolumeID, 10)
}

// pinByAlias is pinByName for a folder that has one of the other names of a
// ComicVine volume. A wrong one is easy to get, so neither database may have
// anything that is really called that, and only one volume may fit.
func (r *Runner) pinByAlias(folder parse.Folder, foreign edition, items []unmatchedIssue) string {
	if folder.Series == "" || folder.Year == 0 || allCollections(items) {
		return ""
	}
	for _, source := range []string{store.SourceComicVine, store.SourceGCD} {
		idx, err := r.volumes(source)
		if err != nil {
			log.Printf("match: %s volume index: %v", source, err)
			return ""
		}
		if len(idx.named(folder.Series)) > 0 {
			return ""
		}
	}
	idx, err := r.volumes(store.SourceComicVine)
	if err != nil {
		return ""
	}
	if foreign.language != "" {
		if foreign.in(idx.alsoNamed(folder.Series), folder.Year) {
			return ""
		}
		if !foreign.named {
			foreign = edition{}
		}
	}
	pick := slices.DeleteFunc(idx.alsoNamed(folder.Series), func(v localcv.Volume) bool {
		y, err := strconv.Atoi(v.StartYear)
		return err != nil || folder.Year-y > yearSlack || y-folder.Year > yearSlack || !foreign.is() && metadata.ReprintPublisher(v.Publisher)
	})
	if len(pick) != 1 {
		return ""
	}
	return strconv.FormatInt(pick[0].VolumeID, 10)
}

// edition is what is known of the language of a series' comics. named is whether its
// folder, half of its files or the publisher in them say that it isn't English, and
// language the one to look for first, "" for the originals (enrichment.EditionOf).
type edition struct {
	named    bool
	language string
}

func (e edition) is() bool { return e.named || e.language != "" }

// in is whether one of the volumes may be the edition in that language of a series
// that began in year, 0 when that isn't known.
func (e edition) in(list []localcv.Volume, year int) bool {
	return slices.ContainsFunc(list, func(v localcv.Volume) bool {
		y, _ := strconv.Atoi(v.StartYear)
		return metadata.LanguageOf(v.Publisher) == e.language && (year == 0 || y == 0 || y >= year-yearSlack && y <= year+enrichment.LateEdition)
	})
}

func editionOf(st *store.Store, s *store.Series, issues []store.Issue) edition {
	n := 0
	for _, i := range issues {
		if metadata.ForeignName(i.Filename) {
			n++
		}
	}
	return edition{
		named:    metadata.ForeignName(filepath.Base(s.FolderPath)) || metadata.ReprintPublisher(s.Publisher) || n > 0 && 2*n >= len(issues),
		language: enrichment.EditionOf(st, s, issues),
	}
}

func allCollections(items []unmatchedIssue) bool {
	if len(items) == 0 {
		return false
	}
	for _, it := range items {
		if !it.file.IsCollection {
			return false
		}
	}
	return true
}

// tieBreakByFiles narrows same-name candidates using what is in the folder.
// Numbered singles: keep the volumes that carry the most of those numbers.
// Only trades: keep the one-issue volumes — that is how the dump files a
// standalone collection. Returns the input unchanged when nothing separates.
func (r *Runner) tieBreakByFiles(cands []localcv.Volume, items []unmatchedIssue, source string) []localcv.Volume {
	numbers := map[string]bool{}
	trades := 0
	for _, it := range items {
		switch {
		case it.file.IsCollection:
			trades++
		case it.file.Number != "":
			number := parse.NormalizeNumber(it.file.Number)
			numbers[number] = true
			numbers[parse.WithoutVariant(number)] = true
		}
	}
	if len(numbers) > 0 {
		best, bestN := []localcv.Volume(nil), 0
		for _, v := range cands {
			issues, err := r.issuesFor(source, v.VolumeID)
			if err != nil {
				continue
			}
			n := 0
			for i := range issues {
				if numbers[parse.NormalizeNumber(issues[i].IssueNumber)] {
					n++
				}
			}
			switch {
			case n > bestN:
				best, bestN = []localcv.Volume{v}, n
			case n == bestN && n > 0:
				best = append(best, v)
			}
		}
		if bestN > 0 {
			return best
		}
		return cands
	}
	if trades > 0 && trades == len(items) {
		var ones []localcv.Volume
		for _, v := range cands {
			if v.IssueCount == 1 {
				ones = append(ones, v)
			}
		}
		if len(ones) > 0 {
			return ones
		}
	}
	return cands
}

// ErrOffline means the series is in a folder declared offline: its files
// can't be read, so nothing about its match may change.
var ErrOffline = errors.New("the folder of this series is offline; connect it and try again")

// libraryGone reports whether a configured library root has disappeared, which
// is the only thing that means "the drive unmounted".
//
// This exists to tell two very different fs.ErrNotExist cases apart:
//
//   - A file, or an entire series folder, is missing while the roots are still
//     there. The DB is simply out of date — a quarter of this library's issue
//     rows name files that moved, and a reorg renamed six series folders
//     outright. Skipping the issue is correct; aborting would mean the first
//     stale row anywhere stops the whole batch.
//   - A root is missing. The library lives on an external drive, so this is an
//     unmount, and continuing would rewrite every remaining series as no_match
//     against files we simply cannot see.
//
// Testing the roots rather than the series folder is the point: a root vanishes
// only on unmount, and survives any rename underneath it. Do not "simplify"
// this back to statting the series folder — a renamed folder is
// filesystem-identical to an unmounted one, so that check cannot work.
//
// With no roots configured we never abort: an empty list means the caller gave
// us no unmount signal to test, and silently stopping the batch would be worse
// than carrying on.
func (r *Runner) libraryGone() bool {
	r.rootsMu.RLock()
	roots := r.roots
	r.rootsMu.RUnlock()
	for _, root := range roots {
		if store.RootOffline(root) {
			continue // declared away; its series are skipped before they get here
		}
		// Anything other than "not there" (a permission error, say) counts as
		// present: the conservative choice is to skip one issue, not the run.
		if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// LookupIssue resolves an upstream issue id in its own source for display
// in the review console. A ComicVine id never resolves against GCD or vice
// versa — the id spaces overlap.
func (r *Runner) LookupIssue(source, upstreamID string) (*localcv.Issue, error) {
	id, err := strconv.ParseInt(upstreamID, 10, 64)
	if err != nil {
		return nil, err
	}
	if source == store.SourceGCD {
		if r.gcd == nil {
			return nil, gcd.ErrNotFound
		}
		iss, _, err := r.gcd.IssueByID(id)
		return iss, err
	}
	return r.cv.IssueByID(id)
}

// pinByTags is the ComicVine volume that the numbers in the comics' own details
// are in, "" when there are none in the dump or they are in more than one.
func (r *Runner) pinByTags(seriesID string, items []unmatchedIssue) (string, error) {
	tags, err := r.st.ListVineTags(seriesID)
	if err != nil {
		return "", err
	}
	volume := int64(0)
	for _, u := range items {
		tag := tags[u.iss.ID]
		in := int64(tag.Volume)
		if tag.Issue != 0 {
			up, err := r.cv.IssueByID(int64(tag.Issue))
			if errors.Is(err, localcv.ErrNotFound) {
				continue // newer than the dump
			}
			if err != nil {
				return "", err
			}
			in = up.VolumeID
		}
		if in != 0 && volume != 0 && in != volume {
			return "", nil
		}
		volume = max(volume, in)
	}
	if volume == 0 {
		return "", nil
	}
	return strconv.FormatInt(volume, 10), nil
}

// seriesTitle is what the series' folder says to parse.ParseFileIn.
func seriesTitle(s store.Series, issues []store.Issue) string {
	names := make([]string, len(issues))
	for i, iss := range issues {
		names[i] = filepath.Base(iss.Filename)
	}
	return parse.SeriesTitle(store.SeriesFolderName(&s), names)
}

// fileOf reads a comic's file name, given its series and seriesTitle, and takes
// the number it is listed with. A folder of
// collected editions says what is in it: "Batman/TPB/Batman 01.cbz" is no issue 1.
func fileOf(s *store.Series, iss store.Issue, title string) parse.File {
	f := parse.ParseFileIn(filepath.Base(iss.Filename), title)
	if book := store.BookFormat(s.FolderPath); book != "" && !f.IsCollection {
		f.IsCollection, f.Format = true, book
	}
	if !f.IsCollection && iss.Number != "" { // typed, or from the comic's own details
		f.Number = iss.Number
	}
	return f
}

// bindByNumber binds items into upIssues by issue number and writes one
// issue_match row per hit under source. A numberless file ("Devil's Reign
// TPB", a one-shot) in a one-issue list can only be that issue — Verify
// already ignores the number against such a volume. Numbered files nothing
// bound come back as remaining for the live/Metron passes; numberless ones
// don't, since those passes bind by number too. Votes are the caller's:
// every hit is a vote for the volume the caller pinned.
func (r *Runner) bindByNumber(ctx context.Context, folder parse.Folder, items []unmatchedIssue, upIssues []localcv.Issue, source string, penalties map[string]string) (map[string]int, int, []unmatchedIssue, error) {
	byNumber := make(map[string]*localcv.Issue, len(upIssues))
	for i := range upIssues {
		key := parse.NormalizeNumber(upIssues[i].IssueNumber)
		if _, exists := byNumber[key]; !exists {
			byNumber[key] = &upIssues[i]
		}
	}
	states := map[string]int{}
	bound := 0
	var remaining []unmatchedIssue
	for _, u := range items {
		if err := ctx.Err(); err != nil {
			return states, bound, remaining, err
		}
		// A one-file folder against a volume KNOWN to have exactly one issue can
		// only be that issue — bind it even if the file carries a stray number
		// token and isn't tagged a collection (e.g. a single "Life Story" book
		// vs a numberless GCD issue). Gated on VolumeIssueCount, not just
		// len(upIssues) == 1: a name-pinned volume's candidate list can be one
		// row deep only because the dump's coverage of it is sparse, not because
		// the volume itself is a one-shot — TestRunnerNamePinRejectedWhenNumbersDoNotBind
		// covers that case, where the real volume has 7 issues.
		soleFileSoleIssue := len(items) == 1 && len(upIssues) == 1 && upIssues[0].VolumeIssueCount == 1
		var up *localcv.Issue
		if u.file.Number != "" && !(u.file.IsCollection && len(upIssues) == 1) && !soleFileSoleIssue {
			up, _ = parse.ByNumber(byNumber, u.file.Number)
		} else if len(upIssues) == 1 {
			up = &upIssues[0]
		}
		if up == nil || u.isOther(up.CoverDate) {
			if u.file.Number != "" {
				remaining = append(remaining, u)
			}
			continue
		}
		v := Verify(folder, u.file, up)
		if u.file.IsCollection {
			if err := r.st.SetIssueFormatIfBlank(u.iss.ID, v.Format); err != nil {
				return states, bound, remaining, err
			}
			if err := r.st.SetIssueNumberIfBlank(u.iss.ID, u.file.Number); err != nil {
				return states, bound, remaining, err
			}
		}
		states[v.State]++
		for k, msg := range v.Penalties {
			penalties[k] = msg
		}
		bound++
		if err := r.st.UpsertIssueMatch(store.IssueMatch{
			IssueID:    u.iss.ID,
			Source:     source,
			UpstreamID: strconv.FormatInt(up.IssueID, 10),
			State:      v.State,
			Confidence: 0,
			Method:     MethodVolumeNumber,
		}); err != nil {
			return states, bound, remaining, err
		}
	}
	return states, bound, remaining, nil
}

// liveBind matches items by normalized issue number against the live
// ComicVine volume list and writes an issue_match row per hit. A live API
// failure is logged and skipped — the offline result already stands, and a
// downed API must not fail the series.
func (r *Runner) liveBind(ctx context.Context, folder parse.Folder, items []unmatchedIssue, volumeID int64) (map[string]int, []unmatchedIssue, error) {
	if r.live == nil || len(items) == 0 {
		return nil, items, nil // no live pass: everything is a leftover
	}
	upIssues, err := r.live.ListVolumeIssues(int(volumeID))
	if err != nil {
		log.Printf("match: live volume %d: %v", volumeID, err)
		return nil, items, nil // live down: everything is a leftover
	}
	byNumber := make(map[string]comicvine.Issue, len(upIssues))
	for _, u := range upIssues {
		key := parse.NormalizeNumber(u.Number)
		if _, exists := byNumber[key]; !exists {
			byNumber[key] = u
		}
	}

	states := map[string]int{}
	var leftover []unmatchedIssue
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return states, leftover, err
		}
		if it.file.Number == "" {
			continue // unnumbered: no provider can number-bind it
		}
		up, ok := parse.ByNumber(byNumber, it.file.Number)
		if !ok || it.isOther(up.CoverDate) {
			leftover = append(leftover, it)
			continue
		}
		// The live response has no volume name/year, so Verify only checks
		// what it can — the number. The volume itself was already pinned.
		v := Verify(folder, it.file, &localcv.Issue{
			IssueID:     int64(up.ID),
			VolumeID:    volumeID,
			IssueNumber: up.Number,
			IssueName:   up.Title,
			CoverDate:   up.CoverDate,
		})
		if err := r.st.UpsertIssueMatch(store.IssueMatch{
			IssueID:    it.iss.ID,
			Source:     store.SourceComicVine,
			UpstreamID: strconv.Itoa(up.ID),
			State:      v.State,
			Confidence: 0,
			Method:     MethodLiveVolumeNumber,
		}); err != nil {
			return states, leftover, err
		}
		states[v.State]++
	}
	return states, leftover, nil
}

// metronBind is the last number-binding pass: Metron's issue list for the
// series carrying this ComicVine volume id as its cross-reference. Rows it
// writes carry Source=metron and the Metron issue id, so Apply resolves them
// against Metron, not the dump. Every failure is logged and swallowed — a
// downed fallback must never fail the series.
func (r *Runner) metronBind(ctx context.Context, folder parse.Folder, items []unmatchedIssue, cvVolumeID int64) map[string]int {
	if r.metron == nil || len(items) == 0 {
		return nil
	}
	ms, err := r.metron.SeriesByCVID(int(cvVolumeID))
	if err != nil {
		if !errors.Is(err, metron.ErrNotFound) {
			log.Printf("match: metron series cv_id=%d: %v", cvVolumeID, err)
		}
		return nil
	}
	upIssues, err := r.metron.ListSeriesIssues(ms.ID)
	if err != nil {
		log.Printf("match: metron issues series=%d: %v", ms.ID, err)
		return nil
	}
	byNumber := make(map[string]metron.IssueResult, len(upIssues))
	for _, u := range upIssues {
		key := parse.NormalizeNumber(u.Number)
		if _, exists := byNumber[key]; !exists {
			byNumber[key] = u
		}
	}

	states := map[string]int{}
	for _, it := range items {
		if ctx.Err() != nil {
			return states
		}
		if it.file.Number == "" {
			continue
		}
		up, ok := parse.ByNumber(byNumber, it.file.Number)
		if !ok || it.isOther(up.CoverDate) {
			continue
		}
		// Same shape liveBind uses: Verify checks what it can (the number
		// plus the volume name/year Metron does give us).
		v := Verify(folder, it.file, &localcv.Issue{
			VolumeID:        cvVolumeID,
			IssueNumber:     up.Number,
			CoverDate:       up.CoverDate,
			VolumeName:      ms.Name,
			VolumeStartYear: strconv.Itoa(ms.YearBegan),
		})
		if err := r.st.UpsertIssueMatch(store.IssueMatch{
			IssueID:    it.iss.ID,
			Source:     store.SourceMetron,
			UpstreamID: strconv.Itoa(up.ID),
			State:      v.State,
			Confidence: 0,
			Method:     MethodMetronVolumeNumber,
		}); err != nil {
			log.Printf("match: metron upsert %s: %v", it.iss.ID, err)
			return states
		}
		states[v.State]++
	}
	return states
}

// metronSeriesFallback matches a folder that got zero volume votes from the
// CV passes (typically: every issue post-dates the dump, so nothing hashed).
// It searches Metron by the parsed folder name, requires a year agreement
// when the folder has one, and — critically — requires a ComicVine cv_id:
// our match and enrichment tables are CV-keyed, and a Metron-only series
// cannot feed them (spec defers provider-qualified ids until a real need).
// Returns per-state counts and the accepted CV volume id, or ("", nil).
func (r *Runner) metronSeriesFallback(ctx context.Context, folder parse.Folder, items []unmatchedIssue) (map[string]int, string) {
	if r.metron == nil || folder.Series == "" || len(items) == 0 {
		return nil, ""
	}
	results, err := r.metron.SearchSeries(folder.Series)
	if err != nil {
		log.Printf("match: metron search %q: %v", folder.Series, err)
		return nil, ""
	}
	// Check the top few candidates only: a broad name can return hundreds,
	// and each acceptance check costs a series-detail request.
	// ponytail: fixed top-5 cutoff; score candidates if it ever misses.
	const maxCandidates = 5
	for i, cand := range results {
		if i >= maxCandidates || ctx.Err() != nil {
			break
		}
		if folder.Year != 0 && cand.YearBegan != 0 && cand.YearBegan != folder.Year {
			continue
		}
		ms, err := r.metron.GetSeries(cand.ID)
		if err != nil {
			log.Printf("match: metron series %d: %v", cand.ID, err)
			continue
		}
		if ms.CVID == 0 {
			log.Printf("match: metron series %d (%s) has no cv_id, skipping", ms.ID, ms.Name)
			continue
		}
		states := r.metronBind(ctx, folder, items, int64(ms.CVID))
		bound := 0
		for _, n := range states {
			bound += n
		}
		if bound == 0 {
			continue // name matched but no issue numbers lined up — wrong series
		}
		return states, strconv.Itoa(ms.CVID)
	}
	return nil, ""
}

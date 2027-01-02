package match

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/rthaines211/gutter-server/enrichment"
	"github.com/rthaines211/gutter-server/match/localcv"
	"github.com/rthaines211/gutter-server/match/pagehash"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// Misfiled is a file in a confirmed folder whose first-page hash belongs to
// a different (non-annual) volume: probably the wrong folder, a human's call.
type Misfiled struct{ IssueID, Filename, VolumeID string }

// FillResult reports what FillConfirmed did to a confirmed series' new files.
type FillResult struct {
	Bound    []string
	Unbound  []string
	Misfiled []Misfiled
}

// FillConfirmed binds the issues of a confirmed series that have no match
// row yet: new pulls into a known folder. It binds through the series'
// confirmed source, offline dump first, and never touches the series' own
// confirmed state.
func (r *Runner) FillConfirmed(ctx context.Context, s store.Series) (FillResult, error) {
	var res FillResult
	if store.FolderOffline(s.FolderPath) {
		return res, ErrOffline
	}
	m, err := r.st.GetSeriesMatch(s.ID)
	if err != nil {
		return res, err
	}
	if m.State != store.MatchStateConfirmed || m.DontMatch || m.VolumeID == "" {
		return res, nil
	}
	vid, err := strconv.ParseInt(m.VolumeID, 10, 64)
	if err != nil {
		return res, fmt.Errorf("series %s: bad volume id %q", s.ID, m.VolumeID)
	}

	issues, err := r.st.ListIssues(s.ID)
	if err != nil {
		return res, err
	}
	if store.SomeOffline(s.FolderPath, issues) {
		return res, ErrOffline
	}
	matches, err := r.st.ListIssueMatchesForSeries(s.ID)
	if err != nil {
		return res, err
	}
	has := make(map[string]bool, len(matches))
	for _, im := range matches {
		has[im.IssueID] = true
	}
	folder, err := r.st.MatchFolder(&s)
	if err != nil {
		return res, err
	}
	title := seriesTitle(s, issues)
	ownAnnuals := r.annualVolume(folder, m.Source, m.VolumeID)
	other, err := enrichment.OtherRun(r.st, &s, issues)
	if err != nil {
		return res, err
	}

	// items is every unmatched issue; numbered is the subset the number
	// passes may bind. Annuals bind only by first-page hash (spec §2), except
	// in a folder of annuals whose volume is those annuals.
	var items, numbered []unmatchedIssue
	for _, iss := range issues {
		// Every issue, matched or not (Ruling E): a touched series then
		// renames consistently instead of mixing year/no-year templates.
		f := fileOf(&s, iss, title)
		if err := r.recordParsedFormat(iss.ID, f); err != nil {
			return res, err
		}
		if has[iss.ID] {
			continue
		}
		items = append(items, unmatchedIssue{iss, f, other})
		if f.Format != "annual" || ownAnnuals {
			numbered = append(numbered, unmatchedIssue{iss, f, other})
		}
	}
	if len(items) == 0 {
		return res, nil
	}

	bound := map[string]bool{}
	switch m.Source {
	case store.SourceGCD:
		if r.gcd != nil {
			up, err := r.gcd.IssuesBySeries(vid)
			if err != nil {
				return res, err
			}
			if _, _, _, err := r.bindByNumber(ctx, folder, numbered, up, store.SourceGCD, map[string]string{}); err != nil {
				return res, err
			}
		}
	case store.SourceMetron:
		r.metronBind(ctx, folder, numbered, vid)
	default: // comicvine
		var rest []unmatchedIssue
		for _, u := range items {
			hit, mis, err := r.fillByHash(s, u, vid)
			if err != nil {
				return res, err
			}
			if mis != nil {
				res.Misfiled = append(res.Misfiled, *mis)
				bound[u.iss.ID] = true // settled: not unbound, not retried below
				continue
			}
			if !hit && (u.file.Format != "annual" || ownAnnuals) {
				rest = append(rest, u)
			}
		}
		if len(rest) > 0 {
			up, err := r.cv.IssuesByVolume(vid)
			if err != nil {
				return res, err
			}
			_, _, remaining, err := r.bindByNumber(ctx, folder, rest, up, store.SourceComicVine, map[string]string{})
			if err != nil {
				return res, err
			}
			if r.live != nil && len(remaining) > 0 {
				_, remaining, _ = r.liveBind(ctx, folder, remaining, vid)
			}
			r.metronBind(ctx, folder, remaining, vid)
		}
	}

	// Re-read: the bind helpers write rows rather than returning ids.
	after, err := r.st.ListIssueMatchesForSeries(s.ID)
	if err != nil {
		return res, err
	}
	now := make(map[string]bool, len(after))
	for _, im := range after {
		now[im.IssueID] = true
	}
	for _, u := range items {
		switch {
		case now[u.iss.ID]:
			res.Bound = append(res.Bound, u.iss.ID)
		case !bound[u.iss.ID]:
			res.Unbound = append(res.Unbound, u.iss.Filename)
		}
	}
	return res, nil
}

// fillAndApply is FillConfirmed, and gives the comics their details: those it
// just bound, and those an earlier run bound without. It returns both.
func (r *Runner) fillAndApply(ctx context.Context, s store.Series) ([]string, error) {
	fr, err := r.FillConfirmed(ctx, s)
	if err != nil {
		return nil, err
	}
	bare, err := r.st.MatchedWithoutDetails(s.ID)
	if err != nil {
		return nil, err
	}
	filled := fr.Bound
	m, err := r.st.GetSeriesMatch(s.ID)
	if err != nil {
		return nil, err
	}
	volume := 0
	if m.Source == store.SourceComicVine {
		volume, _ = strconv.Atoi(m.VolumeID)
	}
	newer := r.newerIssues(volume)
	for id, upstream := range bare {
		n, err := strconv.ParseInt(upstream, 10, 64)
		if err != nil || slices.Contains(filled, id) {
			continue
		}
		if _, err := r.cv.IssueByID(n); err == nil {
			filled = append(filled, id)
		} else if _, ok := newer(int(n)); ok { // else there are none to give
			filled = append(filled, id)
		}
	}
	if len(filled) == 0 {
		return nil, nil
	}
	if err := r.Apply(s.ID); err != nil {
		return nil, err
	}
	return filled, r.st.TouchSeries(s.ID)
}

// firstPage is pagehash.FirstPageMD5 for a comic, from the store when its file is as it
// was then. A comic that couldn't be read is opened again: that can be the drive's doing.
func (r *Runner) firstPage(issueID, path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if r.cv.IsEmpty() {
		return "", nil // nothing knows comics by their first page, so none is opened
	}
	stamp := store.FileStamp{Size: fi.Size(), MTime: fi.ModTime().UnixMilli()}
	sum, ok, err := r.st.FirstPage(issueID, stamp)
	if err != nil {
		return "", err
	}
	if ok {
		if sum == "" {
			return "", pagehash.ErrNoPages
		}
		return sum, nil
	}
	sum, err = pagehash.FirstPageMD5(path)
	if err != nil && !errors.Is(err, pagehash.ErrNoPages) {
		return "", err
	}
	if kept := r.st.KeepFirstPage(issueID, stamp, sum); kept != nil {
		log.Printf("match: %v", kept) // it's opened again next time
	}
	return sum, err
}

// fillByHash tries the first-page hash for one new file. hit means a match
// row was written (into the confirmed volume, or an annual's own volume);
// mis is set when the hash belongs to another volume.
func (r *Runner) fillByHash(s store.Series, u unmatchedIssue, vid int64) (bool, *Misfiled, error) {
	sum, err := r.firstPage(u.iss.ID, filepath.Join(store.IssueDir(s.FolderPath, u.iss.ID, u.iss.Filename, u.iss.Root), u.iss.Filename))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && r.libraryGone() {
			return false, nil, err
		}
		return false, nil, nil // unreadable file: leave it to the number passes
	}
	up, err := r.cv.IssueByFirstPageMD5(sum)
	if errors.Is(err, localcv.ErrNotFound) || (err == nil && metadata.ReprintPublisher(up.Publisher)) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if up.VolumeID != vid && u.file.Format != "annual" {
		return false, &Misfiled{IssueID: u.iss.ID, Filename: u.iss.Filename,
			VolumeID: strconv.FormatInt(up.VolumeID, 10)}, nil
	}
	if u.file.Number != "" && !u.file.IsCollection && parse.NormalizeNumber(u.file.Number) != parse.NormalizeNumber(up.IssueNumber) {
		// Whoever typed another number knows better.
		if typed, err := r.st.NumberTyped(u.iss.ID); err != nil || typed {
			return false, nil, err
		}
	}
	folder, err := r.st.MatchFolder(&s)
	if err != nil {
		return false, nil, err
	}
	v := Verify(folder, u.file, up)
	return true, nil, r.st.UpsertIssueMatch(store.IssueMatch{
		IssueID:    u.iss.ID,
		Source:     store.SourceComicVine,
		UpstreamID: strconv.FormatInt(up.IssueID, 10),
		State:      v.State,
		Method:     MethodFirstPageMD5,
	})
}

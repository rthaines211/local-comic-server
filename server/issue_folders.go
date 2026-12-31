package server

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// Some downloaders put every issue in a folder of its own: "Saga 001 (2012)",
// "Saga 002 (2012)". This file joins those folders into one series: that of the
// folder they are in when it is named like them ("Saga/Saga 001"), else a loose
// one (store.LooseFolder), which the comics beside them named "Saga 003.cbz" are
// in too.

// issueFolderEntry is a folder named after one issue.
type issueFolderEntry struct {
	at     int // in entries
	name   parse.IssueFolder
	agrees bool // it holds that issue, and nothing else
	stays  bool // it is listed in the series already
	hasRow bool // it is a series of its own
}

// holdsIssue reports whether a comic can be the issue its folder is named after.
func holdsIssue(comic string, f parse.IssueFolder) bool {
	n := parse.ReadNumber(comic, f.Series)
	if n.Value == "" {
		return true
	}
	if n.Volume || n.Value != f.Number {
		return false
	}
	title := store.LooseSeriesName(comic, "")
	if title == "" || titleKey(title) == titleKey(f.Series) {
		return true
	}
	words, want := parse.Words(comic), parse.Words(f.Series) // "saga-001-digital.cbz"
	return len(words) >= len(want) && slices.Equal(words[:len(want)], want)
}

// clash reports whether two folders hold the same number of two runs: "Batman
// 001 (2011)" and "Batman 001 (2016)". A cover date can be next year's.
func clash(a, b parse.IssueFolder) bool {
	d := a.Year - b.Year
	return a.Number == b.Number && a.Year != 0 && b.Year != 0 && (d < -1 || d > 1)
}

// otherRun reports whether f is of other years than all the folders that are in
// the series.
func otherRun(f parse.IssueFolder, group []issueFolderEntry) bool {
	return f.Year != 0 && !slices.ContainsFunc(group, func(o issueFolderEntry) bool {
		d := f.Year - o.name.Year
		return o.stays && (o.name.Year == 0 || d >= -1 && d <= 1)
	})
}

// joinIssueFolders turns the folders of one issue each among entries into parts
// of their series. It takes two of a title, or three when their numbers could be
// part of it ("Area 51"). One that is listed in the series stays there. What the
// database holds for each moves with it: see adoptParts.
func joinIssueFolders(st *store.Store, ids scanIDs, entries []seriesEntry, isRoot map[string]bool, coverDir string, protected func(*store.Series) bool, note func(string)) ([]seriesEntry, error) {
	groups := map[string][]issueFolderEntry{}
	var keys []string
	count := map[string]int{} // series id -> comics that aren't in such a folder
	of := map[string]string{} // key -> the series that the folders are listed in
	for i, e := range entries {
		if !e.loose && len(e.parts) == 0 {
			if f, ok := parse.ParseIssueFolder(e.name); ok {
				s := looseRow(st, e, filepath.Dir(e.dir))
				if s != nil {
					f.Series = filepath.Base(s.FolderPath) // it is listed there
				}
				key := comicKey(filepath.Dir(e.dir)) + "\x00" + titleKey(f.Series)
				if s != nil {
					if other := of[key]; other != "" && other != s.ID {
						key += "\x00" + s.ID // two series whose names are read as one now
					}
					of[key] = s.ID
				}
				if groups[key] == nil {
					keys = append(keys, key)
				}
				groups[key] = append(groups[key], issueFolderEntry{at: i, name: f, agrees: len(e.comics) == 1 && holdsIssue(e.comics[0], f)})
				continue
			}
		}
		count[ids.of(e)] += e.count()
	}
	if len(groups) == 0 {
		return entries, nil
	}

	moved := map[int]bool{}        // entries that became a part
	heads := map[int]seriesEntry{} // entries that got parts
	added := map[int]seriesEntry{} // new entries, by the first of their parts
	for _, key := range keys {
		group := groups[key]
		place := group[0].at // of a series that's new
		first := entries[place]
		head, at, ok := issueFoldersSeries(st, ids, entries, first, group[0].name.Series, isRoot)
		if !ok {
			continue
		}
		id := ids.of(head)
		listed, err := listedFolders(st, id)
		if err != nil {
			return nil, err
		}
		any := false
		for i, f := range group {
			group[i].stays = listed[comicKey(entries[f.at].dir)]
			any = any || group[i].stays
			if group[i].hasRow, err = st.SeriesExists(ids.of(entries[f.at])); err != nil {
				return nil, err
			}
		}
		if group, err = withoutDecided(st, ids, entries, group, protected, note); err != nil {
			return nil, err
		}
		var parts []seriesPart
		if group, err = agreeing(st, ids, entries, id, group, note); err != nil {
			return nil, err
		}
		n, plain, clashes := count[id], false, false
		for i, f := range group {
			if !f.stays {
				if !f.agrees {
					continue
				}
				if slices.ContainsFunc(group, func(o issueFolderEntry) bool { return (o.stays || o.agrees) && clash(f.name, o.name) }) {
					clashes = true
					continue
				}
				if any && f.hasRow && otherRun(f.name, group) {
					continue // it was left out for a clash with a folder that's gone
				}
			}
			n++
			plain = plain || f.name.Plain
			parts = append(parts, seriesPart{seriesEntry: entries[group[i].at], kind: issueFolder, number: f.name.Number})
		}
		if len(parts) == 0 || !any && (clashes || n < 2 || n < 3 && !plain) {
			continue
		}
		in := map[string]bool{}
		for _, p := range adoptParts(st, ids, id, head, parts, coverDir, protected, note) {
			head.parts = append(head.parts, p)
			in[p.dir] = true
		}
		if len(in) == 0 {
			continue
		}
		for _, f := range group {
			moved[f.at] = moved[f.at] || in[entries[f.at].dir]
		}
		if at >= 0 {
			heads[at] = head
		} else {
			added[place] = head
		}
	}

	var out []seriesEntry
	for i, e := range entries {
		if h, ok := added[i]; ok {
			out = append(out, h)
		}
		if h, ok := heads[i]; ok {
			e = h
		}
		if !moved[i] {
			out = append(out, e)
		}
	}
	return out, nil
}

// agreeing leaves out the folders whose match or typed details the series can't
// take, as it has others or most of the folders do. The one with what the series
// takes comes first, which is where adoptParts looks.
func agreeing(st *store.Store, ids scanIDs, entries []seriesEntry, id string, group []issueFolderEntry, note func(string)) ([]issueFolderEntry, error) {
	keep, err := st.SeriesClaims(id)
	if err != nil {
		return nil, err
	}
	claims := make([]store.SeriesClaims, len(group))
	for i, f := range group {
		if claims[i], err = st.SeriesClaims(ids.of(entries[f.at])); err != nil {
			return nil, err
		}
	}
	first := -1
	if keep.Empty() {
		most := 0
		for i, c := range claims {
			n := 0
			for _, o := range claims {
				if o.Within(c) && !o.Empty() {
					n++
				}
			}
			if !c.Empty() && n > most {
				first, most, keep = i, n, c
			}
		}
	}
	var out []issueFolderEntry
	if first >= 0 {
		out = append(out, group[first])
	}
	for i, f := range group {
		if i == first {
			continue
		}
		if !claims[i].Within(keep) {
			note(fmt.Sprintf("keeping %s as its own series: it has its own match or edits", entries[f.at].dir))
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

// issueFoldersSeries finds the series that first, a folder of one issue of
// title, belongs to. at is its index in entries, -1 for one not listed yet. ok
// is false when that is no series of its own.
func issueFoldersSeries(st *store.Store, ids scanIDs, entries []seriesEntry, first seriesEntry, title string, isRoot map[string]bool) (head seriesEntry, at int, ok bool) {
	parent := filepath.Dir(first.dir)
	// One that is listed in a loose series stays in that.
	if looseRow(st, first, parent) == nil && !isRoot[parent] && store.IssueFolderOf(first.name, parent) {
		head = seriesEntry{name: filepath.Base(parent), dir: parent, root: first.root}
		if _, _, part := partOf(head, isRoot); part {
			return head, -1, false
		}
	} else {
		head = seriesEntry{name: title, dir: store.LooseFolder(parent, title), root: first.root, loose: true}
		// It keeps the spelling it was first given.
		if s, err := st.GetSeries(ids.of(head)); err == nil && store.IsLoose(s.FolderPath) && strings.EqualFold(store.DiskFolder(s.FolderPath), parent) {
			head.name = filepath.Base(s.FolderPath)
			head.dir = store.LooseFolder(parent, head.name)
		}
	}
	for i, e := range entries {
		if e.loose == head.loose && e.above() == head.above() && ids.of(e) == ids.of(head) && (e.loose || e.dir == head.dir) {
			return e, i, true
		}
	}
	return head, -1, true
}

// listedFolders are the folders, by comicKey, that hold a series' comics.
func listedFolders(st *store.Store, id string) (map[string]bool, error) {
	comics, err := listedComics(st, id)
	out := map[string]bool{}
	for path := range comics {
		out[comicKey(filepath.Dir(path))] = true
	}
	return out, err
}

// listedComics are the paths of a series' comics, nil when it has no row.
func listedComics(st *store.Store, id string) (map[string]bool, error) {
	s, err := st.GetSeries(id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	issues, err := st.ListIssues(id)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(issues))
	for _, iss := range issues {
		out[filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename)] = true
	}
	return out, nil
}

// withoutDecided leaves out the folders that joining would take something from
// that adoptParts doesn't look at: a typed name, a choice about annuals, or
// "don't match" when others of them may be matched.
func withoutDecided(st *store.Store, ids scanIDs, entries []seriesEntry, group []issueFolderEntry, protected func(*store.Series) bool, note func(string)) ([]issueFolderEntry, error) {
	own := map[int]bool{} // stays a series of its own
	dont, rows := map[int]bool{}, 0
	for _, f := range group {
		s, err := st.GetSeries(ids.of(entries[f.at]))
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if protected(s) {
			continue
		}
		rows++
		chosen, err := st.AnnualChosen(s.ID)
		if err != nil {
			return nil, err
		}
		claims, err := st.SeriesClaims(s.ID)
		if err != nil {
			return nil, err
		}
		own[f.at] = chosen || store.NameTyped(s)
		if claims.DontMatch {
			dont[f.at] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(group), func(f issueFolderEntry) bool {
		out := own[f.at] || dont[f.at] && len(dont) < rows
		if out {
			note(fmt.Sprintf("keeping %s as its own series: it has its own name or choices", entries[f.at].dir))
		}
		return out
	}), nil
}

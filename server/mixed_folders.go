package server

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// A folder is a series, except one that mixes several ("Downloads"): its comics
// are series by their own names and details, as loose comics are. Such a series
// has the made-up folder store.LooseFolder(<the folder>, <its name>).

// mixedTitles gives each comic of a folder its series' title, or ok = false
// when the folder is one series. That is so unless nothing in it is named after
// the folder and there are numbered comics of two titles or more. A year in the
// folder's name ("Saga (2012)") says it is a series too, and so do files
// numbered in the order to read them ("01 - Avengers 5").
//
// split says the folder was taken apart before, so it stays so.
func mixedTitles(e seriesEntry, comics []string, split bool) (titles map[string]string, ok bool) {
	folder := parse.ParseFolder(e.name)
	if store.PlainFolder(filepath.Base(e.dir)) {
		folder.Year = 0 // "Weekly/2016": the year isn't a series'
	}
	issues := make([]store.Issue, len(comics))
	for i, c := range comics {
		issues[i].Filename = c
	}
	if !split && (folder.Year != 0 || len(comics) < 2 || store.NumberedToRead(issues)) {
		return nil, false
	}
	named := map[string]string{}
	for _, c := range comics {
		named[c] = store.LooseSeriesName(c, "")
	}
	mixed := func() bool {
		numbered := map[string]bool{}
		for c, t := range named {
			if t == "" {
				continue
			}
			if related(folder.Series, t) {
				return false
			}
			if n := parse.ReadNumber(c, ""); n.Value != "" && !n.Volume {
				numbered[titleKey(t)] = true
			}
		}
		return len(numbered) > 1
	}
	if !split && !mixed() {
		return nil, false
	}
	// Only now the files are opened.
	for _, c := range comics {
		tag, read := seriesTag(filepath.Join(e.comicsDir(), c))
		if !read && !split {
			return nil, false // can't tell in this scan
		}
		if tag != "" {
			named[c] = tag
		}
	}
	if !split && !mixed() {
		return nil, false
	}
	return named, true
}

// titleKey tells titles apart: "The Sandman" and "Sandman" are one.
func titleKey(title string) string {
	if k := parse.CanonicalKey(title); k != "" {
		return k
	}
	return title
}

// related reports whether one of two titles starts with the other, word by
// word: the folder "Civil War" and "Civil War - Front Line".
func related(a, b string) bool {
	x, y := parse.Words(parse.ArticleFirst(a)), parse.Words(parse.ArticleFirst(b))
	for _, w := range []*[]string{&x, &y} {
		if len(*w) > 1 && slices.Contains([]string{"the", "a", "an"}, (*w)[0]) {
			*w = (*w)[1:]
		}
	}
	n := min(len(x), len(y))
	return n > 0 && slices.Equal(x[:n], y[:n]) || titleKey(a) == titleKey(b)
}

type tagRead struct{ stamp, series string }

var seriesTags sync.Map // path -> tagRead, so each file is opened once

// seriesTag is the series a comic's own details name. read is false when the
// drive didn't give us the file.
func seriesTag(path string) (series string, read bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	stamp := fmt.Sprintf("%d|%d", fi.Size(), fi.ModTime().UnixNano())
	if v, ok := seriesTags.Load(path); ok && v.(tagRead).stamp == stamp {
		return v.(tagRead).series, true
	}
	if incloud.OnlyThere(path, fi) {
		return "", false
	}
	type result struct {
		series string
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		defer caught("scanner: reading "+path, func() { ch <- result{} })
		data, err := archive.ReadDetails(path)
		if err != nil {
			ch <- result{err: err}
			return
		}
		info, err := metadata.ParseComicInfo(data)
		if err != nil {
			ch <- result{} // damaged details say nothing
			return
		}
		ch <- result{series: info.Series}
	}()
	var r result
	select {
	case r = <-ch:
	case <-time.After(scanFileTimeout):
		return "", false
	}
	if r.err != nil && !fileReads(path) {
		return "", false
	}
	if scanFileDelay > 0 {
		time.Sleep(scanFileDelay)
	}
	// It names a folder in a path, though a made-up one.
	series = strings.Trim(strings.Join(strings.Fields(strings.ReplaceAll(r.series, "/", "-")), " "), ". ")
	if len(parse.Words(series)) == 0 {
		series = ""
	}
	seriesTags.Store(path, tagRead{stamp, series})
	return series, true
}

// splitMixed takes the folders that mix series apart. What the database holds
// for such a folder as one series goes with its comics: see store.SplitSeries.
// It stays whole when that would lose a match or something typed in. made has
// the series it added.
func splitMixed(st *store.Store, ids scanIDs, entries []seriesEntry, isRoot map[string]bool, coverDir string, news arrivals, protected func(*store.Series) bool, note func(string)) (out []seriesEntry, made map[string]bool, err error) {
	all, err := st.ListSeries()
	if err != nil {
		return nil, nil, err
	}
	issues, err := st.ListIssueFiles()
	if err != nil {
		return nil, nil, err
	}
	apart := map[string][]*store.Series{} // comicKey of a folder -> the series it was split into
	apartIDs := map[string]bool{}         // series ids of folders that are split, in any library folder
	for i := range all {
		s := &all[i]
		if !store.IsLoose(s.FolderPath) {
			continue
		}
		dir := store.DiskFolder(s.FolderPath)
		// One made of folders of one issue each (joinIssueFolders) says
		// nothing of the comics beside them.
		if !slices.ContainsFunc(issues[s.ID], func(i store.IssueFile) bool {
			return comicKey(store.IssueDir(s.FolderPath, i.ID, i.Filename, i.Root)) == comicKey(dir)
		}) {
			continue
		}
		apart[comicKey(dir)] = append(apart[comicKey(dir)], s)
		if root, ok := store.RootOf(dir); ok && root != dir {
			rel, _ := filepath.Rel(root, dir)
			apartIDs[store.FolderSeriesID(rel)] = true
		}
	}
	made = map[string]bool{}
	for _, e := range entries {
		if _, _, part := partOf(e, isRoot); part || e.loose {
			out = append(out, e)
			continue
		}
		parts, err := splitFolder(st, ids, e, apart[comicKey(e.dir)], apartIDs[entryID(e)], coverDir, news, protected, note, made)
		if err != nil {
			return nil, nil, err
		}
		if len(parts) > 0 && parts[0].loose {
			apartIDs[entryID(e)] = true
		}
		out = append(out, parts...)
	}
	return out, made, nil
}

// splitFolder is splitMixed for one folder. rows are the series it was split
// into before.
func splitFolder(st *store.Store, ids scanIDs, e seriesEntry, rows []*store.Series, split bool, coverDir string, news arrivals, protected func(*store.Series) bool, note func(string), made map[string]bool) ([]seriesEntry, error) {
	whole := []seriesEntry{e}
	row, err := st.GetSeries(ids.of(e))
	if errors.Is(err, store.ErrNotFound) {
		row, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row != nil && protected(row) {
		return whole, nil
	}
	if row != nil {
		if root, ok := store.RootOf(row.FolderPath); ok && root != e.root {
			row = nil // the same folder in another library folder
		}
	}

	// A comic stays in the series it is in, whatever is said of it later.
	var groups []*seriesEntry
	byKey := map[string]*seriesEntry{} // by title and by id
	group := func(name string) *seriesEntry {
		if g := byKey[titleKey(name)]; g != nil {
			return g
		}
		g := &seriesEntry{name: name, dir: store.LooseFolder(e.dir, name), root: e.root, loose: true}
		id := "id:" + ids.of(*g)
		if have := byKey[id]; have != nil {
			g = have
		} else {
			groups = append(groups, g)
			byKey[id] = g
		}
		byKey[titleKey(name)] = g
		return g
	}
	in := map[string]*seriesEntry{} // comicKey -> its series
	for _, s := range rows {
		name := filepath.Base(s.FolderPath)
		g := byKey[titleKey(name)]
		if g == nil {
			g = group(name)
		} else if g.dir != s.FolderPath {
			// "Sandman, The" and "The Sandman" were two series before their names
			// were read as one. They stay two, with what each has.
			g = &seriesEntry{name: name, dir: s.FolderPath, root: e.root, loose: true}
			groups = append(groups, g)
			byKey["id:"+ids.of(*g)] = g
		}
		issues, err := st.ListIssues(s.ID)
		if err != nil {
			return nil, err
		}
		for _, iss := range issues {
			in[comicKey(filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename, iss.Root), iss.Filename))] = g
		}
	}
	at := func(c string) string { return comicKey(filepath.Join(e.dir, c)) }
	var open []string
	for _, c := range e.comics {
		if in[at(c)] == nil {
			open = append(open, c)
		}
	}
	split = split || len(rows) > 0
	titles, ok := mixedTitles(e, open, split)
	if !ok {
		return whole, nil
	}

	if row != nil && len(rows) == 0 {
		stays, err := settleRow(st, ids, e, row, titles, coverDir, note)
		if err != nil {
			return nil, err
		}
		if stays {
			return whole, nil
		}
	}
	rest := e
	rest.comics = nil
	for _, c := range e.comics {
		g := in[at(c)]
		if g == nil && titles[c] != "" {
			g = group(titles[c])
		}
		if g == nil { // "001.cbz": nothing says what it is of
			rest.comics = append(rest.comics, c)
			continue
		}
		g.comics = append(g.comics, c)
	}

	// The row's comics move before the scan could take them for new.
	var parts []store.SeriesPart
	var out []seriesEntry
	for _, g := range groups {
		if len(g.comics) == 0 {
			continue
		}
		out = append(out, *g)
		if row == nil {
			continue
		}
		p := store.SeriesPart{Series: store.Series{ID: ids.of(*g), Name: store.SeriesName(g.name), FolderPath: g.dir, CreatedAt: news.series(*g)}}
		for _, c := range g.comics {
			p.Comics = append(p.Comics, comicFile{root: e.root, dir: e.dir, name: c}.id())
		}
		parts = append(parts, p)
	}
	if len(parts) > 0 {
		for _, p := range parts {
			exists, err := st.SeriesExists(p.ID)
			if err != nil {
				return nil, err
			}
			made[p.ID] = made[p.ID] || !exists
		}
		if err := st.SplitSeries(row.ID, parts); err != nil {
			return nil, err
		}
		note(fmt.Sprintf("%s holds %d series, which are listed one by one now", e.dir, len(parts)))
	}
	if len(rest.comics) > 0 {
		out = append(out, rest)
	}
	return out, nil
}

// settleRow deals with what the user decided for a folder while it was one
// series. When its comics so far are all of one title, that series is what they
// decided about, and it takes the row with it. Otherwise the folder stays.
func settleRow(st *store.Store, ids scanIDs, e seriesEntry, row *store.Series, titles map[string]string, coverDir string, note func(string)) (stays bool, err error) {
	issues, err := st.ListIssues(row.ID)
	if err != nil {
		return false, err
	}
	title, one := "", len(issues) > 0
	for _, iss := range issues {
		t, there := titles[iss.Filename]
		if !there { // the file is gone
			t = store.LooseSeriesName(iss.Filename, "")
		}
		if t == "" || (title != "" && titleKey(t) != titleKey(title)) {
			one = false
			break
		}
		if title == "" {
			title = t
		}
	}
	if one {
		to := seriesEntry{name: title, dir: store.LooseFolder(e.dir, title), root: e.root, loose: true}
		id := ids.of(to)
		if taken, err := st.SeriesExists(id); err != nil || taken {
			return true, err
		}
		name := store.NameAfterRename(row, title)
		if err := st.MigrateSeriesFolder(row.ID, id, to.dir, name, nil); err != nil {
			return false, err
		}
		if err := st.TouchSeries(id); err != nil {
			log.Printf("scanner: touch %s: %v", id, err)
		}
		if coverDir != "" {
			os.Rename(filepath.Join(coverDir, store.CoverFile("series", row.ID)), filepath.Join(coverDir, store.CoverFile("series", id)))
		}
		note(fmt.Sprintf("%s holds other series now, the one it had is %s", e.dir, title))
		row.ID = id
		return false, nil
	}
	decided, err := st.Decided(row)
	if err != nil {
		return false, err
	}
	if !decided {
		decided, err = typedGenres(st, row, e)
		if err != nil {
			return false, err
		}
	}
	if decided {
		note(fmt.Sprintf("keeping %s as one series, though it mixes several: it has its own match or edits", e.dir))
	}
	return decided, nil
}

// typedGenres reports whether a series has other genres than the comic they
// were read from: nothing else tells when someone typed them.
func typedGenres(st *store.Store, row *store.Series, e seriesEntry) (bool, error) {
	have, err := st.ListSeriesGenres(row.ID)
	if err != nil || len(have) == 0 {
		return false, err
	}
	data, err := archive.ReadDetails(filepath.Join(e.root, row.CoverPath))
	if err != nil {
		return true, nil
	}
	info, err := metadata.ParseComicInfo(data)
	return err != nil || !slices.Equal(have, collectGenres([]string{info.Genre})), nil
}

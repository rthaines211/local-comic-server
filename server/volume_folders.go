package server

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/store"
)

// Kavita's layout keeps one series in several folders: "Naruto/Volume 1",
// "Naruto/Volume 2", "Naruto/Specials". This file joins those folders into
// the series of the folder above them. Komga's layout has none of them, so
// nothing changes there.

// A folder that is a volume of the series above it. A year is not a volume
// number, so "v2016" doesn't match, and folderKind turns away any name with
// a year in it.
var volumeFolderRe = regexp.MustCompile(`(?i)^(?:volume|vol|v|tome|season)[.\s_-]*(\d{1,3}(?:\.\d+)?)(?:\D.*)?$`)

// A year outside parentheses: "Batman Vol. 2 2011".
var bareYearRe = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)

// Folders that hold a whole series' volumes or chapters under a plain name.
var plainFolderRe = regexp.MustCompile(`(?i)^(?:volumes|chapters)$`)

var specialsFolderRe = regexp.MustCompile(`(?i)^(?:specials?|extras?|omakes?|artbooks?)$`)

type folderKind int

const (
	ownSeries folderKind = iota
	volumeFolder
	plainFolder
	specialsFolder
)

// classifyFolder says what a folder is to the folder above it, from the two
// names, and its volume number. The series' own name may come first ("Naruto
// v01" in "Naruto"). A folder with a year in its name is a run of its own:
// "Batman/Batman Vol. 2 (2011)" is another book than "Batman Vol. 1 (1940)",
// and Kavita keeps such folders apart too. Unless the folder above has a year:
// then that one is the run, and "Batman (2016)/Vol. 2 (2017)" a volume of it.
func classifyFolder(name, parent string) (folderKind, float64) {
	above := parse.ParseFolder(parent)
	if above.Year == 0 && parse.ParseFolder(name).Year != 0 {
		return ownSeries, 0
	}
	rest := strings.TrimSpace(fnGroupRe.ReplaceAllString(name, " "))
	if series := above.Series; series != "" && len(rest) > len(series) && strings.EqualFold(rest[:len(series)], series) {
		if tail := rest[len(series):]; strings.ContainsAny(tail[:1], " -_.,:") {
			rest = strings.TrimLeft(tail, " -_.,:")
		}
	}
	if above.Year == 0 && bareYearRe.MatchString(rest) {
		return ownSeries, 0
	}
	if m := volumeFolderRe.FindStringSubmatch(rest); m != nil {
		n, _ := strconv.ParseFloat(m[1], 64)
		return volumeFolder, n
	}
	if plainFolderRe.MatchString(rest) {
		return plainFolder, 0
	}
	if specialsFolderRe.MatchString(rest) {
		return specialsFolder, 0
	}
	return ownSeries, 0
}

// inSpecials reports whether a comic in dir is a special of the series in folder.
func inSpecials(folder, dir string) bool {
	for d := dir; d != folder; d = filepath.Dir(d) {
		if rel, err := filepath.Rel(folder, d); err != nil || !filepath.IsLocal(rel) {
			return false
		}
		if kind, _ := classifyFolder(filepath.Base(d), filepath.Base(filepath.Dir(d))); kind == specialsFolder {
			return true
		}
	}
	return false
}

// seriesPart is one folder inside a series' own whose comics it lists.
type seriesPart struct {
	seriesEntry
	kind   folderKind // specialsFolder wins over the volume it is in
	volume float64    // volumeFolder only
}

// partOf returns the series folder that dir belongs to, and dir as a part of
// it. ok is false when dir is a series of its own. A part directly under a
// library folder has no series folder above it.
func partOf(e seriesEntry, isRoot map[string]bool) (dir string, part seriesPart, ok bool) {
	part = seriesPart{seriesEntry: e, kind: plainFolder}
	dir = e.dir
	if e.loose {
		return dir, part, false
	}
	for {
		parent := filepath.Dir(dir)
		if isRoot[parent] || parent == dir {
			break
		}
		kind, volume := classifyFolder(filepath.Base(dir), filepath.Base(parent))
		if kind == ownSeries {
			break
		}
		if kind == specialsFolder || (kind == volumeFolder && part.kind != specialsFolder) {
			part.kind, part.volume = kind, volume
		}
		dir = parent
	}
	return dir, part, dir != e.dir
}

// joinVolumeFolders turns the volume and Specials folders among entries into
// parts of the series above them. What the database already holds for such a
// folder moves with it: see adoptParts. protected says a stored series must
// be left alone in this scan.
func joinVolumeFolders(st *store.Store, ids scanIDs, entries []seriesEntry, isRoot map[string]bool, coverDir string, protected func(*store.Series) bool, note func(string)) []seriesEntry {
	type group struct {
		dir   string
		root  string
		parts []seriesPart
	}
	groups := map[string]*group{}
	target := make([]string, len(entries)) // the series folder each entry goes to
	for i, e := range entries {
		dir, part, ok := partOf(e, isRoot)
		target[i] = dir
		if !ok {
			continue
		}
		g := groups[dir]
		if g == nil {
			g = &group{dir: dir, root: e.root}
			groups[dir] = g
		}
		g.parts = append(g.parts, part)
	}
	if len(groups) == 0 {
		return entries
	}
	byDir := map[string]seriesEntry{}
	for _, e := range entries {
		byDir[e.dir] = e
	}
	head := func(g *group) seriesEntry {
		if e, ok := byDir[g.dir]; ok {
			return e
		}
		return seriesEntry{name: filepath.Base(g.dir), dir: g.dir, root: g.root}
	}

	// Issue ids are relative to one library folder, so a series lives in one.
	// When the same series folder is in two, the one that has the id keeps
	// it, and the other one's volumes stay series of their own.
	owner := map[string]string{} // series id -> library folder
	for i, e := range entries {
		if g := groups[target[i]]; g != nil {
			e = head(g)
		}
		id := ids.of(e)
		if _, ok := owner[id]; ok {
			continue
		}
		owner[id] = e.root
		if s, err := st.GetSeries(id); err == nil {
			if root, ok := store.RootOf(s.FolderPath); ok {
				// protected first: nothing may open an offline folder.
				if protected(s) {
					owner[id] = root
				} else if _, err := os.Stat(s.FolderPath); err == nil {
					owner[id] = root
				}
			}
		}
	}

	joined := map[string][]seriesPart{} // series folder -> its parts
	moved := map[string]bool{}          // folders that became a part
	listed := map[string]seriesEntry{}  // series id each part would have had -> the part
	dirs := make([]string, 0, len(groups))
	for dir := range groups {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		g := groups[dir]
		id := ids.of(head(g))
		onlySpecials := len(head(g).comics) == 0
		for _, p := range g.parts {
			onlySpecials = onlySpecials && p.kind == specialsFolder
		}
		// A lone "Specials" says little: the folder above it may be a
		// publisher's.
		if onlySpecials || owner[id] != g.root {
			continue
		}
		for _, p := range adoptParts(st, ids, id, head(g), g.parts, coverDir, protected, note) {
			joined[dir] = append(joined[dir], p)
			moved[p.dir] = true
			listed[ids.of(p.seriesEntry)] = p.seriesEntry
		}
	}

	var out []seriesEntry
	done := map[string]bool{}
	for i, e := range entries {
		if parts := joined[target[i]]; len(parts) > 0 && !done[target[i]] {
			done[target[i]] = true
			h := head(groups[target[i]])
			h.parts = parts
			out = append(out, h)
		}
		if moved[e.dir] || done[e.dir] {
			continue
		}
		if p, ok := listed[ids.of(e)]; ok {
			// The same volume in another library folder: its comics would have
			// the ids of the ones already listed.
			note(fmt.Sprintf("skipping %s: same volume as %s in another library folder", e.dir, p.dir))
			continue
		}
		out = append(out, e)
	}
	return out
}

// adoptParts returns the parts that join series id, after moving what the
// database holds for each into it. A part stays a series of its own when
// joining would lose something: it is matched to another book than the rest,
// or has details typed in by hand that the others don't share.
func adoptParts(st *store.Store, ids scanIDs, id string, head seriesEntry, parts []seriesPart, coverDir string, protected func(*store.Series) bool, note func(string)) []seriesPart {
	parent, err := st.GetSeries(id)
	exists := err == nil
	if (err != nil && !errors.Is(err, store.ErrNotFound)) || (exists && protected(parent)) {
		// The series can't be changed in this scan. A part it already lists
		// has no row of its own and must not be given one.
		var in []seriesPart
		for _, p := range parts {
			if _, err := st.GetSeries(ids.of(p.seriesEntry)); errors.Is(err, store.ErrNotFound) {
				in = append(in, p)
			}
		}
		return in
	}

	var keep store.SeriesClaims
	if exists {
		if keep, err = st.SeriesClaims(id); err != nil {
			log.Printf("scanner: reading %s: %v", id, err)
			return nil
		}
	}
	fromParent := !keep.Empty()
	claims := map[string]store.SeriesClaims{} // series id of a part with a row
	apart := map[string]bool{}                // it stays its own series
	carrier := ""                             // whose match and details the series takes
	for _, p := range parts {
		pid := ids.of(p.seriesEntry)
		s, err := st.GetSeries(pid)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		var c store.SeriesClaims
		if err == nil {
			c, err = st.SeriesClaims(pid)
		}
		if err != nil || protected(s) {
			apart[pid] = true
			continue
		}
		claims[pid] = c
		if !fromParent && !c.Empty() && keep.Within(c) {
			keep, carrier = c, pid
		}
	}
	if carrier == "" && !fromParent && !exists {
		for _, p := range parts { // "don't match this" is a decision too
			if pid := ids.of(p.seriesEntry); claims[pid].DontMatch {
				carrier = pid
				break
			}
		}
	}

	var in []seriesPart
	merged := map[string]bool{}
	for _, p := range parts {
		pid := ids.of(p.seriesEntry)
		c, hasRow := claims[pid]
		if hasRow && !merged[pid] && !apart[pid] {
			if !c.Within(keep) {
				apart[pid] = true
				note(fmt.Sprintf("keeping %s as its own series: it has its own match or edits", p.dir))
			} else if err := st.JoinSeries(pid, id, head.dir, head.name, pid == carrier); err != nil {
				log.Printf("scanner: joining %s to %s: %v", pid, id, err)
				apart[pid] = true
			} else {
				merged[pid] = true
				note(fmt.Sprintf("joined %s to series %s", p.dir, head.name))
				if coverDir != "" {
					os.Remove(filepath.Join(coverDir, "series_"+pid+".jpg"))
				}
			}
		}
		if !apart[pid] {
			in = append(in, p)
		}
	}
	return in
}

// count is how many comics the entry holds, its parts included.
func (e seriesEntry) count() int {
	n := len(e.comics)
	for _, p := range e.parts {
		n += len(p.comics)
	}
	return n
}

// hasParts reports whether the series or one of its twins has parts.
func (e seriesEntry) hasParts() bool {
	for _, tw := range e.twins {
		if len(tw.parts) > 0 {
			return true
		}
	}
	return len(e.parts) > 0
}

// joinedFiles is files for a series with parts, in reading order: by volume,
// then comics outside any volume, then specials. Numbers may start again in
// every volume, so two comics are the same issue only when a twin has both
// the same number and the same volume or folder.
func (e seriesEntry) joinedFiles(skip func(string)) []comicFile {
	type placed struct {
		comicFile
		rank   int
		volume float64
		twin   int
	}
	var out []placed
	volumes := false
	for _, s := range append([]seriesEntry{e}, e.twins...) {
		for _, p := range s.parts {
			volumes = volumes || p.kind == volumeFolder
		}
	}
	seen := map[string]string{} // dedup key -> path of the kept copy, earlier twins only
	for i, s := range append([]seriesEntry{e}, e.twins...) {
		mine := map[string]string{}
		add := func(dir string, comics []string, kind folderKind, volume float64) {
			rel, _ := filepath.Rel(s.comicsDir(), dir)
			for _, c := range comics {
				f := placed{comicFile: comicFile{root: s.root, dir: dir, name: c}, rank: 1, twin: i}
				where := "folder:" + strings.ToLower(rel)
				switch kind {
				case volumeFolder:
					f.rank, f.volume = 0, volume
					where = fmt.Sprintf("volume:%g", volume)
					if len(comics) == 1 {
						f.volumeNumber = strconv.FormatFloat(volume, 'f', -1, 64)
					}
				case specialsFolder:
					f.rank, f.special = 2, true
				default:
					// "Naruto v11.cbz" beside "Volume 1" to "Volume 10".
					if m := fnVolNumRe.FindStringSubmatch(c); volumes && m != nil {
						f.rank = 0
						f.volume, _ = strconv.ParseFloat(m[1], 64)
					}
				}
				path := filepath.Join(dir, c)
				keys := []string{where + "/name:" + strings.ToLower(c)}
				if p := parse.ParseFile(c); p.Number != "" {
					keys = append(keys, where+"/num:"+p.Format+"#"+normalizeIssueNum(p.Number))
				}
				dup := ""
				for _, k := range keys {
					if kept, ok := seen[k]; ok {
						dup = kept
						break
					}
				}
				if dup != "" {
					skip(fmt.Sprintf("skipping %s: same issue as %s", path, dup))
					continue
				}
				for _, k := range keys {
					mine[k] = path
				}
				out = append(out, f)
			}
		}
		add(s.comicsDir(), s.comics, plainFolder, 0)
		for _, p := range s.parts {
			add(p.dir, p.comics, p.kind, p.volume)
		}
		for k, v := range mine {
			if _, ok := seen[k]; !ok {
				seen[k] = v
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.volume != b.volume {
			return a.volume < b.volume
		}
		if a.name != b.name {
			return naturalLess(a.name, b.name)
		}
		return naturalLess(a.dir, b.dir)
	})
	files := make([]comicFile, len(out))
	for i, f := range out {
		files[i] = f.comicFile
	}
	return files
}

var fnVolNumRe = regexp.MustCompile(`(?i)\b(?:v|vol\.?|volume)\s*(\d{1,3}(?:\.\d+)?)\b`)

// adoptPathCase gives stored issues of a series with parts the path on disk
// when the two differ only in case (a folder renamed "volume 1" -> "Volume 1"),
// keeping their rows. Without it the scan would replace them.
func adoptPathCase(st *store.Store, s *store.Series, files []comicFile, coverDir string) error {
	issues, err := st.ListIssues(s.ID)
	if err != nil {
		return err
	}
	onDisk := map[string]bool{}
	byPath := map[string]comicFile{} // lower-case path -> file
	for _, f := range files {
		onDisk[f.id()] = true
		byPath[strings.ToLower(filepath.Join(f.dir, f.name))] = f
	}
	stored := map[string]bool{}
	for _, iss := range issues {
		stored[iss.ID] = true
	}
	var pairs []store.IDPair
	for _, iss := range issues {
		if onDisk[iss.ID] {
			continue
		}
		f, ok := byPath[strings.ToLower(filepath.Join(store.IssueDir(s.FolderPath, iss.ID, iss.Filename), iss.Filename))]
		if !ok || stored[f.id()] {
			continue
		}
		stored[f.id()] = true
		pairs = append(pairs, store.IDPair{Old: iss.ID, New: f.id(), Filename: f.name})
	}
	if len(pairs) == 0 {
		return nil
	}
	if err := st.MigrateSeriesFolder(s.ID, s.ID, s.FolderPath, s.Name, pairs); err != nil {
		return err
	}
	if err := st.TouchSeries(s.ID); err != nil {
		log.Printf("scanner: touch %s: %v", s.ID, err)
	}
	for _, p := range pairs {
		if coverDir != "" {
			os.Remove(filepath.Join(coverDir, "comic_"+p.Old+".jpg"))
		}
	}
	return nil
}

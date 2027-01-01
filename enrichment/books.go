package enrichment

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// Books have volumes of their own on ComicVine: those that collect a series are the
// issues of one volume ("Paper Girls", trade paperbacks), and a graphic novel is the
// only issue of another.

func isBooks(v comicvine.Volume) bool {
	return Books(v.Description) || parse.ParseFile(v.Name).IsCollection
}

func namedLike(name string, v comicvine.Volume) bool {
	return nameScore(name, v.Name) == scoreExactName ||
		// "Paper Girls TPB"
		parse.ParseFile(v.Name).IsCollection && nameScore(name, parse.ParseFile(v.Name).Series) == scoreExactName
}

// booksOf is the volume of the books that collect a series, for a folder that has only
// those. ok is false unless just one can be meant.
func booksOf(w Wanted, list []comicvine.Volume) (only comicvine.Volume, ok bool) {
	if !w.Collected || w.Mixed || w.foreign() || NormalizeName(w.Name) == "" {
		return only, false
	}
	runs := 0 // series of single issues that have the name
	n := 0
	for _, v := range list {
		if !namedLike(w.Name, v) || metadata.ReprintPublisher(v.Publisher) {
			continue
		}
		if !isBooks(v) {
			if v.CountOfIssues >= 3 {
				runs++
			}
			continue
		}
		if w.YearNamed && v.StartYear > 0 && (v.StartYear < w.Year-1 || v.StartYear > w.Year+2) {
			continue // the books of another series: they begin within two years
		}
		only = v
		n++
	}
	if n != 1 || only.CountOfIssues < w.Issues {
		return only, false
	}
	if w.Publisher != "" && only.Publisher != "" && !samePublisher(w.Publisher, only.Publisher) {
		return only, false
	}
	// Batman's books can be of any Batman, unless a year says which.
	return only, runs < 2 || only.StartYear > 0 && (w.YearNamed || near(w.Year, only.StartYear))
}

// aBook is one title in a folder of separate books, with the comics that have it.
type aBook struct {
	title  string
	year   int
	issues []store.Issue
}

// numbered is whether they are Vol. 1 and so on of something.
func (b aBook) numbered() bool {
	return !slices.ContainsFunc(b.issues, func(i store.Issue) bool {
		return parse.ReadNumber(i.Filename, b.title).Value == ""
	})
}

// separateBooks takes a folder apart that has books of several titles and no single
// issues. nil for any other.
func (w *Worker) separateBooks(s *store.Series) ([]aBook, error) {
	issues, err := w.Store.ListIssues(s.ID)
	if err != nil || len(issues) < 2 {
		return nil, err
	}
	k := kindsOf(s, issues)
	if k.count[book]+k.count[unnumbered] < len(issues) {
		return nil, nil
	}
	details, err := w.Store.ListFileDetails(s.ID)
	if err != nil {
		return nil, err
	}
	var out []aBook
	for _, i := range issues {
		if metadata.ForeignName(i.Filename) {
			return nil, nil
		}
		f := parse.ParseFile(i.Filename)
		title := cmp.Or(details[i.ID].Series, f.Series)
		if title == "" { // "300 (1998).cbz"
			title = strings.TrimSuffix(i.Filename, filepath.Ext(i.Filename))
		}
		title, year, _ := lookup(&store.Series{Name: title, Year: f.Year})
		if NormalizeName(title) == "" {
			return nil, nil
		}
		at := slices.IndexFunc(out, func(b aBook) bool { return NormalizeName(b.title) == NormalizeName(title) })
		if at < 0 {
			out = append(out, aBook{title: title, year: year})
			at = len(out) - 1
		}
		out[at].issues = append(out[at].issues, i)
	}
	if len(out) < 2 {
		return nil, nil
	}
	return out, nil
}

// commonName is how many volumes of one name there can be for the name alone to tell
// a book: ComicVine has a few editions of Watchmen, and dozens of volumes named Superman.
const commonName = 5

// theBook is the volume that is a graphic novel, or the first edition of it.
func theBook(b aBook, list []comicvine.Volume) (comicvine.Volume, bool) {
	var named, inside []comicvine.Volume
	for _, v := range list {
		if metadata.ReprintPublisher(v.Publisher) {
			continue
		}
		if nameScore(b.title, v.Name) == scoreExactName || volumeFacts(v).aliased(b.title) {
			named = append(named, v)
		} else if _, rest, ok := strings.Cut(v.Name, ": "); ok && len(strings.Fields(spelled(b.title))) >= 3 && nameScore(b.title, rest) == scoreExactName {
			inside = append(inside, v) // The Killing Joke is Batman: The Killing Joke
		}
	}
	if len(named) == 0 {
		named = inside
	}
	if len(named) == 0 || len(named) > commonName {
		return comicvine.Volume{}, false
	}
	var fits []comicvine.Volume
	for _, v := range named {
		// A file's year is that of its edition, never before the first.
		if v.CountOfIssues == 1 && (b.year == 0 || v.StartYear == 0 || v.StartYear <= b.year+1) {
			fits = append(fits, v)
		}
	}
	if len(fits) == 0 {
		return comicvine.Volume{}, false
	}
	for _, v := range fits[1:] {
		if NormalizeName(v.Name) != NormalizeName(fits[0].Name) || !samePublisher(v.Publisher, fits[0].Publisher) {
			return comicvine.Volume{}, false
		}
	}
	slices.SortStableFunc(fits, func(x, y comicvine.Volume) int { return cmp.Compare(x.StartYear, y.StartYear) })
	for _, v := range fits {
		if b.year > 0 && v.StartYear == b.year {
			return v, true
		}
	}
	return fits[0], true
}

// titlesTried is how many books are looked up in vain before the folder is taken for
// something else.
const titlesTried = 8

// matchBooks gives each book of a folder of separate ones its own details. did is
// false when it isn't such a folder, or ComicVine knows none of them.
func (w *Worker) matchBooks(s *store.Series) (did bool, err error) {
	books, err := w.separateBooks(s)
	if err != nil || len(books) == 0 {
		return false, err
	}
	comics, err := w.Store.ListIssues(s.ID)
	if err != nil {
		return false, err
	}
	language := EditionOf(w.Store, s, comics)
	type found struct {
		volume comicvine.Volume
		issue  comicvine.Issue
	}
	all := map[string]found{}
	publishers := map[string]bool{}
	for n, b := range books {
		if n == titlesTried && len(all) == 0 {
			return false, nil
		}
		if err := w.room(comicvine.Searches, comicvine.Lists); err != nil {
			return false, err // it goes on from what was saved
		}
		vols, err := w.search(b.title)
		if err != nil {
			return false, err
		}
		numbered := b.numbered()
		v, ok := theBook(b, vols)
		if numbered {
			v, ok = booksOf(Wanted{Name: b.title, Year: b.year, Issues: len(b.issues), Collected: true}, vols)
		}
		if len(inLanguage(language, b.title, vols)) > 0 {
			ok = false // there is an edition in the language of these, so a person says which
		}
		if !ok {
			publishers[""] = true
			continue
		}
		vines, err := w.Client.ListVolumeIssues(v.ID)
		if w.note(err) != nil {
			return false, err
		}
		if !numbered && len(vines) != 1 {
			publishers[""] = true
			continue
		}
		publishers[v.Publisher] = true
		for _, i := range b.issues {
			at := 0
			if numbered {
				number := NormalizeIssueNumber(parse.ReadNumber(i.Filename, b.title).Value)
				at = slices.IndexFunc(vines, func(vi comicvine.Issue) bool { return NormalizeIssueNumber(vi.Number) == number })
			}
			if at >= 0 {
				all[i.ID] = found{v, vines[at]}
			}
		}
	}
	if len(all) == 0 {
		return false, nil
	}

	w.writes.Lock()
	defer w.writes.Unlock()
	if !w.stillQueued(s.ID) {
		return true, nil
	}
	now := time.Now().UnixMilli()
	publisher := ""
	if len(publishers) == 1 {
		for publisher = range publishers {
		}
	}
	// The series keeps its own name and year: it is only the folder of these.
	if err := w.Store.UpsertSeriesEnrichment(store.SeriesEnrichment{SeriesID: s.ID, Publisher: publisher, StartYear: s.Year,
		Creators: "[]", Status: "auto", EnrichedAt: now}); err != nil {
		return true, err
	}
	have, err := w.Store.ListIssueEnrichmentForSeries(s.ID)
	if err != nil {
		return true, err
	}
	var ids []string
	for id, f := range all {
		title := f.volume.Name
		if f.volume.CountOfIssues > 1 {
			title = cmp.Or(f.issue.Title, title)
		}
		creators, err := w.knownPeople(f.issue.ID)
		if err != nil {
			return true, err
		}
		if err := w.Store.UpsertIssueEnrichment(store.IssueEnrichment{IssueID: id, VineID: f.issue.ID, Title: title,
			Summary: cmp.Or(f.issue.Summary, f.volume.Description), CoverDate: f.issue.CoverDate, PageCount: have[id].PageCount,
			Characters: have[id].Characters, Creators: creators, EnrichedAt: now}); err != nil {
			return true, err
		}
		ids = append(ids, id)
	}
	if err := w.Store.SetEnrichmentStatus(s.ID, "enriched"); err != nil {
		return true, err
	}
	w.toFiles(ids)
	if w.Found != nil {
		w.Found(s.ID)
	}
	return true, w.Store.TouchSeries(s.ID)
}

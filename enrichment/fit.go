package enrichment

import (
	"regexp"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// Wanted is what's known of a series someone is finding a volume for. Year is 0
// when it isn't known.
type Wanted struct {
	Name   string
	Year   int
	Issues int
	// YearNamed says Year is in the folder's name, so it's when the series began.
	YearNamed bool
	// Collected says every file is a collected edition (Vol. 2, an omnibus). Only
	// automatic matching looks at it.
	Collected bool
	// Publisher is what the comics or a person say, "" when neither does.
	Publisher string
	// Singles says the files were looked into and are single issues, not books.
	Singles bool
	// Foreign says the names of the folder or the files give another language
	// than English.
	Foreign bool
	// Mixed says the folder holds two series of one name (see mixed), so no volume is
	// right for all of it.
	Mixed bool
	// Language is the one whose editions are looked for first (see EditionOf), "" for
	// the originals. It stays last: see knownOf.
	Language string
}

// WantedFor is what's known of a series in the library.
func WantedFor(st *store.Store, s *store.Series) (Wanted, error) {
	called := *s
	if err := st.NameFromFiles(&called); err != nil {
		return Wanted{}, err
	}
	name, year, named := lookup(&called)
	issues, err := st.ListIssues(s.ID)
	if err != nil {
		return Wanted{}, err
	}
	typed, err := st.YearTyped(s.ID)
	if err != nil {
		return Wanted{}, err
	}
	if typed { // that's when it began, whatever the folder says
		year, named = s.Year, true
	}
	c := lookThrough(s, issues)
	years, err := fileYears(st, s.ID)
	if err != nil {
		return Wanted{}, err
	}
	_, mixed := clashOf(s, issues, years)
	return Wanted{Mixed: mixed, Name: name, Year: year, YearNamed: named, Issues: max(s.IssueCount-c.extra, 0),
		Collected: c.collected, Publisher: s.Publisher, Foreign: c.foreign, Language: EditionOf(st, s, issues)}, nil
}

// foreign is whether the series is an edition in another language.
func (w Wanted) foreign() bool {
	return w.Foreign || w.Language != "" || metadata.ReprintPublisher(w.Publisher)
}

// onlyForeign is whether v is no rival of first because it's the same comic in
// another language: Saga by Urban Comics, for a series nothing says is French.
// One that began in the very year the folder's name gives, when first didn't,
// stays a rival. So does any when the comics name another publisher than first's.
func (w Wanted) onlyForeign(first, v Facts) bool {
	if w.Language != "" { // and then the original is the one that isn't meant
		return w.own(first.Publisher) && !w.own(v.Publisher) && (!w.YearNamed || first.Year == w.Year)
	}
	if w.foreign() || !metadata.ReprintPublisher(v.Publisher) || metadata.ReprintPublisher(first.Publisher) || first.Publisher == "" {
		return false
	}
	if w.Publisher != "" {
		return samePublisher(w.Publisher, first.Publisher)
	}
	return !w.YearNamed || first.Year == w.Year
}

// noRival is whether v can't be meant where first can: an edition in another
// language, or the books that collect first when the files are single issues.
func (w Wanted) noRival(first, v Facts) bool {
	return w.onlyForeign(first, v) || w.Singles && v.Books && !first.Books
}

// booksRe is how ComicVine's descriptions of collected editions begin: "Series of
// trade paperbacks collecting Saga". A series' own can name its books further on.
var booksRe = regexp.MustCompile(`(?i)^(?:(?:an?|the|this|is|ongoing|series|line|set|volume)\s+|of\s+){0,5}` +
	`(?:[\p{L}-]+\s+){0,3}?(?:(?:trade\s+paperbacks?|tpbs?|hardcovers?|omnibus(?:es)?|editions?|collections?|graphic\s+novels?)\b[^.\n]{0,60}?\bcollect(?:s|ing)\b` +
	`|(?:trade\s+paperback|tpb|hardcover)\s+collections?\b)`)

// Books is whether a volume's description says that it is collected editions of
// another one.
func Books(description string) bool {
	return booksRe.MatchString(strings.Join(strings.Fields(description), " "))
}

func samePublisher(a, b string) bool {
	return strings.EqualFold(metadata.OnePublisher(a), metadata.OnePublisher(b))
}

// Facts are what a volume is weighed by.
type Facts struct {
	Name      string
	Year      int
	Issues    int
	Publisher string
	Books     bool // collected editions of another volume
	Aliases   []string
}

// Alias is the other name of a volume that name is, "" when it is the volume's own
// or neither. One that is only alike says nothing: aliases are full of subtitles.
func Alias(name, volume string, aliases []string) string {
	n := NormalizeName(name)
	if n == "" || nameScore(name, volume) == scoreExactName {
		return ""
	}
	for _, a := range aliases {
		if nameScore(name, a) == scoreExactName {
			return a
		}
	}
	return ""
}

func (v Facts) aliased(name string) bool { return Alias(name, v.Name, v.Aliases) != "" }

// Fit points are hundredths of score's, so that two issue counts that both fall
// short still differ.
const (
	fitExactYear = 5000
	fitNearYear  = 3000 // the year before or after: a cover date, or a reprint
	fitEnough    = 2500 // at least as many issues as the series has
	fitShort     = 7500 // taken off for having none of them, less for having some
	fitClear     = fitExactYear - fitNearYear
	// Only enough to decide between two that are otherwise alike.
	fitOtherwise = 100 // taken off for a The one has and the other hasn't
	// Given to an edition in the language someone reads in: it comes before the original
	// also when that has the very year and the edition is of the year after.
	fitOwn     = fitClear + 100
	fitForeign = 150 // taken off for an edition in another language
	fitBooks   = 120 // taken off for books when the files are single issues
	// Taken off for having the name only among its others: one that is really called
	// that comes first when its year is near.
	fitAlias = 2500
)

// Fit says how well a volume fits, to put the likeliest first for a person.
// score, which decides what's matched without asking, treats years one apart
// and every short count alike. That's right for being sure and wrong for an
// order: of four volumes named Absolute Batman, a 2025 one with 3 issues came
// before the 2024 one with 25, for a 2024 series of 28.
func (w Wanted) Fit(v Facts) int {
	p := 100 * nameScore(w.Name, v.Name)
	if p == 100*scoreExactName && spelled(w.Name) != spelled(v.Name) {
		p -= fitOtherwise
	}
	if v.aliased(w.Name) {
		p = 100*scoreExactName - fitAlias
	}
	switch {
	case w.own(v.Publisher):
		p += fitOwn
	case (w.Language != "" || !w.foreign()) && metadata.ReprintPublisher(v.Publisher):
		p -= fitForeign
	}
	if w.Singles && v.Books {
		p -= fitBooks
	}
	if w.Year > 0 && v.Year > 0 {
		switch w.Year - v.Year {
		case 0:
			p += fitExactYear
		case -1, 1:
			p += fitNearYear
		}
	}
	p += fitEnough
	if short := w.Issues - max(v.Issues, 0); short > 0 {
		p -= fitShort * short / w.Issues
	}
	return p
}

// Order puts the likeliest first. Ones that fit alike keep their order.
func Order[T any](w Wanted, list []T, facts func(T) Facts) {
	Likeliest([]Wanted{w}, list, facts)
}

// Clear is true when the first of an ordered list can be pointed out as the
// likely one: the same name, a year that agrees or isn't known, at least half
// the series' issues, and ahead of the next by more than a small difference.
func Clear(w Wanted, list []Facts) bool {
	if len(list) == 0 || w.Mixed {
		return false
	}
	w = w.settled(list)
	v := list[0]
	if w.Language != "" && !w.own(v.Publisher) {
		return false
	}
	other := v.aliased(w.Name)
	if !other && nameScore(w.Name, v.Name) != scoreExactName || v.Issues*2 < w.Issues {
		return false
	}
	// Another name is only as good as the year beside it.
	if other && (w.Year == 0 || v.Year == 0) {
		return false
	}
	if w.Year > 0 && v.Year > 0 && (w.Year-v.Year > 1 || v.Year-w.Year > 1) {
		return false
	}
	for _, next := range list[1:] {
		if !w.noRival(v, next) {
			return w.Fit(v)-w.Fit(next) >= fitClear
		}
	}
	return true
}

// NearlySure is Clear for accepting many at once, where a person looks each over
// only briefly: nothing known of the series may speak against the first either.
func NearlySure(w Wanted, list []Facts) bool {
	if !Clear(w, list) || NormalizeName(w.Name) == "" {
		return false
	}
	w = w.settled(list)
	v := list[0]
	switch {
	case w.Language != "" && !w.own(v.Publisher):
		return false
	case w.Collected && !parse.ParseFile(v.Name).IsCollection, !w.Collected && v.Books:
		return false
	case w.Language == "" && w.foreign() != metadata.ReprintPublisher(v.Publisher):
		return false
	case w.Publisher != "" && v.Publisher != "" && !samePublisher(w.Publisher, v.Publisher):
		return false
	}
	for _, o := range list[1:] {
		if v.aliased(w.Name) && nameScore(w.Name, o.Name) == scoreExactName {
			return false
		}
	}
	return w.Year > 0 && v.Year > 0 || spelled(w.Name) == spelled(v.Name)
}

func nameScore(name, volume string) int {
	n, vn := NormalizeName(name), NormalizeName(volume)
	switch {
	case n == "" || vn == "":
		// no name signal — award nothing (empty normalized name matches everything
		// via HasPrefix and would produce spurious auto-matches)
		return 0
	case vn == n, strings.ReplaceAll(vn, " ", "") == strings.ReplaceAll(n, " ", ""): // "Spiderman" is Spider-Man
		return scoreExactName
	case strings.HasPrefix(vn, n) || strings.HasPrefix(n, vn):
		return scorePrefixName
	case strings.Contains(vn, n) || strings.Contains(n, vn):
		return scoreWithinName
	}
	return 0
}

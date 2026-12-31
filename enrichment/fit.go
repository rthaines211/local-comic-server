package enrichment

import (
	"strings"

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
	// Foreign says the names of the folder or the files give another language
	// than English.
	Foreign bool
}

// WantedFor is what's known of a series in the library.
func WantedFor(st *store.Store, s *store.Series) (Wanted, error) {
	name, year, named := lookup(s)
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
	return Wanted{Name: name, Year: year, YearNamed: named, Issues: max(s.IssueCount-c.extra, 0),
		Collected: c.collected, Publisher: s.Publisher, Foreign: c.foreign}, nil
}

// foreign is whether the series is an edition in another language.
func (w Wanted) foreign() bool { return w.Foreign || metadata.ReprintPublisher(w.Publisher) }

// onlyForeign is whether v is no rival of first because it's the same comic in
// another language: Saga by Urban Comics, for a series nothing says is French.
// One that began in the very year the folder's name gives, when first didn't,
// stays a rival. So does any when the comics name another publisher than first's.
func (w Wanted) onlyForeign(first, v Facts) bool {
	if w.foreign() || !metadata.ReprintPublisher(v.Publisher) || metadata.ReprintPublisher(first.Publisher) || first.Publisher == "" {
		return false
	}
	if w.Publisher != "" {
		return samePublisher(w.Publisher, first.Publisher)
	}
	return !w.YearNamed || first.Year == w.Year
}

func samePublisher(a, b string) bool {
	return strings.EqualFold(metadata.CanonicalPublisher(a), metadata.CanonicalPublisher(b))
}

// Facts are what a volume is weighed by.
type Facts struct {
	Name      string
	Year      int
	Issues    int
	Publisher string
}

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
	fitForeign   = 150 // taken off for an edition in another language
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
	if !w.foreign() && metadata.ReprintPublisher(v.Publisher) {
		p -= fitForeign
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
	if len(list) == 0 {
		return false
	}
	v := list[0]
	if nameScore(w.Name, v.Name) != scoreExactName || v.Issues*2 < w.Issues {
		return false
	}
	if w.Year > 0 && v.Year > 0 && (w.Year-v.Year > 1 || v.Year-w.Year > 1) {
		return false
	}
	for _, next := range list[1:] {
		if !w.onlyForeign(v, next) {
			return w.Fit(v)-w.Fit(next) >= fitClear
		}
	}
	return true
}

func nameScore(name, volume string) int {
	n, vn := NormalizeName(name), NormalizeName(volume)
	switch {
	case n == "" || vn == "":
		// no name signal — award nothing (empty normalized name matches everything
		// via HasPrefix and would produce spurious auto-matches)
		return 0
	case vn == n:
		return scoreExactName
	case strings.HasPrefix(vn, n) || strings.HasPrefix(n, vn):
		return scorePrefixName
	case strings.Contains(vn, n) || strings.Contains(n, vn):
		return scoreWithinName
	}
	return 0
}

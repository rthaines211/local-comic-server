// Package enrichment matches library series to ComicVine volumes and runs
// the background worker that applies enrichment.
package enrichment

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

var (
	parenRe = regexp.MustCompile(`\([^)]*\)`)
	// "Flash, The" is The Flash.
	theLastRe = regexp.MustCompile(`(?i)^(.*\S)\s*,\s*the\s*$`)
	volRe     = regexp.MustCompile(`\b(?:v|vol\.?|volume)\s*\d+\b`)
	punctRe   = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	spaceRe   = regexp.MustCompile(`\s+`)
	yearRe    = regexp.MustCompile(`\(((?:19|20)\d\d)\)`)
)

// lookup is what to ask ComicVine about a series: its name without the year
// and other brackets, which would only be more words to match, and the year it
// began. The year in the folder's name comes before the files' own, which is
// often the year of one issue: named says it's the folder's. 0 when neither has
// one.
func lookup(s *store.Series) (name string, year int, named bool) {
	year = s.Year
	if m := yearRe.FindStringSubmatch(s.Name); m != nil {
		year, _ = strconv.Atoi(m[1])
		named = true
	}
	name = strings.TrimSpace(spaceRe.ReplaceAllString(parenRe.ReplaceAllString(s.Name, " "), " "))
	name = theLastRe.ReplaceAllString(name, "The $1")
	if name == "" {
		name = s.Name
	}
	return name, year, named
}

// NormalizeName lowercases, drops parenthesized groups ("(2016)") and
// volume suffixes ("Vol. 2", "v3"), and collapses punctuation/whitespace. "&"
// and "+" between names are "and" (parse.Joined). It leaves out a leading The, as people do in the names of folders.
func NormalizeName(s string) string {
	s = spelled(s)
	if rest := strings.TrimPrefix(s, "the "); rest != "" {
		return rest
	}
	return s
}

// spelled is NormalizeName with the The.
func spelled(s string) string {
	s = strings.ToLower(s)
	s = parenRe.ReplaceAllString(s, " ")
	s = volRe.ReplaceAllString(s, " ")
	s = theLastRe.ReplaceAllString(s, "the $1")
	s = parse.Joined(s)
	s = punctRe.ReplaceAllString(s, " ")
	return spaceRe.ReplaceAllString(strings.TrimSpace(s), " ")
}

// NormalizeIssueNumber strips whitespace and leading zeros so "004"
// matches ComicVine's "4". Decimal and unicode numbers pass through.
// If stripping leading zeros leaves a remainder that starts with neither
// a digit nor a dot (e.g. "0a" → "a"), the input is alphanumeric in an
// unexpected way; return the original whitespace-trimmed string unchanged.
func NormalizeIssueNumber(s string) string {
	s = strings.TrimSpace(s)
	trimmed := strings.TrimLeft(s, "0")
	if trimmed == "" {
		if s == "" {
			return ""
		}
		return "0"
	}
	if strings.HasPrefix(trimmed, ".") {
		return "0" + trimmed
	}
	// Guard: if the first rune after zero-stripping is not a digit or dot,
	// the value is an alphanumeric label (e.g. "0a"). Return the trimmed
	// original so "0a" stays "0a" rather than becoming "a".
	r := []rune(trimmed)[0]
	if (r < '0' || r > '9') && r != '.' {
		return s
	}
	return trimmed
}

type MatchDecision struct {
	Auto       bool
	Volume     comicvine.Volume   // valid when Auto
	Candidates []comicvine.Volume // top 5 by score when !Auto; empty = unmatched
}

const (
	scoreExactName  = 100
	scorePrefixName = 40
	scoreWithinName = 20
	scoreYearAgree  = 50
	scoreCountAgree = 25
	scoreCountBad   = -50

	// Auto requires exact name + count agreement (175 with year, 125
	// without when the scanned year is unknown) and a clear margin.
	autoThresholdWithYear = scoreExactName + scoreYearAgree + scoreCountAgree
	autoThresholdNoYear   = scoreExactName + scoreCountAgree
	autoMargin            = 50
)

func score(name string, year, issueCount int, v comicvine.Volume) int {
	s := nameScore(name, v.Name)
	if year > 0 && v.StartYear > 0 {
		diff := year - v.StartYear
		if diff >= -1 && diff <= 1 {
			s += scoreYearAgree
		}
	}
	if v.CountOfIssues >= issueCount {
		s += scoreCountAgree
	} else {
		s += scoreCountBad
	}
	return s
}

func volumeFacts(v comicvine.Volume) Facts {
	return Facts{Name: v.Name, Year: v.StartYear, Issues: v.CountOfIssues, Publisher: v.Publisher, Books: Books(v.Description)}
}

// Match scores search results against the scanned series. Auto-apply only
// when the top candidate hits the full-agreement threshold, clearly beats the
// runner-up, is the one a person would be shown first (see Fit) AND no other
// volume of its name could be meant (see rival); otherwise return the likeliest
// 5 as review candidates.
func Match(w Wanted, results []comicvine.Volume) MatchDecision {
	if len(results) == 0 {
		return MatchDecision{}
	}
	list := append([]comicvine.Volume(nil), results...)
	Order(w, list, volumeFacts)
	could := list
	if w.Publisher != "" && !w.foreign() {
		// The comics say who published them, which rules the foreign editions out.
		could = slices.DeleteFunc(slices.Clone(list), func(v comicvine.Volume) bool { return metadata.ReprintPublisher(v.Publisher) })
		if len(could) == 0 || !samePublisher(w.Publisher, could[0].Publisher) {
			could = list
		}
	}
	if sure(w, could) {
		return MatchDecision{Auto: true, Volume: could[0]}
	}
	return MatchDecision{Candidates: list[:min(len(list), 5)]}
}

// sure is whether the first of the ordered list can be applied without asking.
func sure(w Wanted, list []comicvine.Volume) bool {
	// When the name normalizes to empty (e.g. "Vol 1", "(2016)") every volume
	// receives zero name signal, so a score threshold cannot be trusted.
	if NormalizeName(w.Name) == "" {
		return false
	}
	// Vol. 2 of a series isn't its issue 2, whose title it would be given.
	if w.Collected && !parse.ParseFile(list[0].Name).IsCollection {
		return false
	}
	// A French Saga isn't Image's, whose titles it would be given.
	if w.foreign() && !metadata.ReprintPublisher(list[0].Publisher) {
		return false
	}
	threshold := autoThresholdWithYear
	if w.Year == 0 {
		threshold = autoThresholdNoYear
		// Boys can be The Boys, but then the year has to say so.
		if spelled(w.Name) != spelled(list[0].Name) {
			return false
		}
		// With nothing else found there is only the name, so the publisher mustn't
		// say otherwise.
		if len(list) < 2 && !w.foreign() && (metadata.ReprintPublisher(list[0].Publisher) ||
			w.Publisher != "" && list[0].Publisher != "" && !samePublisher(w.Publisher, list[0].Publisher)) {
			return false
		}
	}
	first := score(w.Name, w.Year, w.Issues, list[0])
	if first < threshold {
		return false
	}
	for _, v := range list[1:] {
		if w.noRival(volumeFacts(list[0]), volumeFacts(v)) {
			continue
		}
		ahead := first-score(w.Name, w.Year, w.Issues, v) >= autoMargin || yearTells(w, list[0], v)
		if !ahead || rival(w, list[0], v) {
			return false
		}
	}
	return true
}

// yearTells is whether v, which began a year before or after first, is the less
// likely one for that alone. score takes both years for the one in the folder's
// name, so the Batman of 2011 tied with its reprints of 2012. The name can be a
// year off, though, and then first is the reprint: so first must also be the
// one whose number of issues is nearer the series' own.
func yearTells(w Wanted, first, v comicvine.Volume) bool {
	if metadata.ReprintPublisher(first.Publisher) && !metadata.ReprintPublisher(v.Publisher) && !w.foreign() {
		return false // "Saga (2013)" may well be the American one of 2012
	}
	return w.YearNamed && first.StartYear == w.Year && v.StartYear > 0 && v.StartYear != w.Year &&
		first.CountOfIssues >= w.Issues && first.CountOfIssues < v.CountOfIssues
}

// rival is whether v could be the series though first scored well ahead of it.
// The score alone let a volume win because the right one was a few issues
// short: ComicVine is often behind.
func rival(w Wanted, first, v comicvine.Volume) bool {
	if nameScore(w.Name, v.Name) != scoreExactName {
		return false
	}
	if w.YearNamed {
		return v.StartYear == w.Year && (first.StartYear != w.Year || nearEnough(w, v))
	}
	// Without a year in the folder's name, the files' own says when one issue
	// came out, not when the series began.
	return nearEnough(w, v)
}

// nearEnough is whether v has at least half the series' issues. Fewer is a
// reprint or a miniseries, not a series ComicVine is behind on.
func nearEnough(w Wanted, v comicvine.Volume) bool { return v.CountOfIssues*2 >= w.Issues }

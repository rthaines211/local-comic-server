// Package enrichment matches library series to ComicVine volumes and runs
// the background worker that applies enrichment.
package enrichment

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/store"
)

var (
	parenRe = regexp.MustCompile(`\([^)]*\)`)
	volRe   = regexp.MustCompile(`\b(?:v|vol\.?|volume)\s*\d+\b`)
	punctRe = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	spaceRe = regexp.MustCompile(`\s+`)
	yearRe  = regexp.MustCompile(`\(((?:19|20)\d\d)\)`)
)

// lookup is what to ask ComicVine about a series: its name without the year
// and other brackets, which would only be more words to match, and the year it
// began. The year in the folder's name comes before the files' own, which is
// often the year of one issue. 0 when neither has one.
func lookup(s *store.Series) (name string, year int) {
	year = s.Year
	if m := yearRe.FindStringSubmatch(s.Name); m != nil {
		year, _ = strconv.Atoi(m[1])
	}
	name = strings.TrimSpace(spaceRe.ReplaceAllString(parenRe.ReplaceAllString(s.Name, " "), " "))
	if name == "" {
		name = s.Name
	}
	return name, year
}

// NormalizeName lowercases, drops parenthesized groups ("(2016)") and
// volume suffixes ("Vol. 2", "v3"), and collapses punctuation/whitespace.
func NormalizeName(s string) string {
	s = strings.ToLower(s)
	s = parenRe.ReplaceAllString(s, " ")
	s = volRe.ReplaceAllString(s, " ")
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
	return Facts{Name: v.Name, Year: v.StartYear, Issues: v.CountOfIssues}
}

// Match scores search results against the scanned series. Auto-apply only
// when the top candidate hits the full-agreement threshold, clearly beats the
// runner-up AND is the one a person would be shown first (see Fit); otherwise
// return the likeliest 5 as review candidates.
func Match(name string, year, issueCount int, results []comicvine.Volume) MatchDecision {
	if len(results) == 0 {
		return MatchDecision{}
	}
	list := append([]comicvine.Volume(nil), results...)
	Order(Wanted{Name: name, Year: year, Issues: issueCount}, list, volumeFacts)
	if sure(name, year, issueCount, list) {
		return MatchDecision{Auto: true, Volume: list[0]}
	}
	return MatchDecision{Candidates: list[:min(len(list), 5)]}
}

// sure is whether the first of the ordered list can be applied without asking.
func sure(name string, year, issueCount int, list []comicvine.Volume) bool {
	// When the name normalizes to empty (e.g. "Vol 1", "(2016)") every volume
	// receives zero name signal, so a score threshold cannot be trusted.
	if NormalizeName(name) == "" {
		return false
	}
	threshold := autoThresholdWithYear
	if year == 0 {
		threshold = autoThresholdNoYear
		// Year-less auto requires at least two results so the margin test is
		// meaningful — a single result trivially "wins" with no real comparison.
		if len(list) < 2 {
			return false
		}
	}
	first := score(name, year, issueCount, list[0])
	if first < threshold {
		return false
	}
	for _, v := range list[1:] {
		if first-score(name, year, issueCount, v) < autoMargin {
			return false
		}
	}
	return true
}

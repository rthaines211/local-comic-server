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
	volRe   = regexp.MustCompile(`\b(?:v|vol\.?|volume)\s*\d+\b`)
	punctRe = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	spaceRe = regexp.MustCompile(`\s+`)
	yearRe  = regexp.MustCompile(`\(((?:19|20)\d\d)\)`)
	// How a folder's name says when a series began: "(2016)", "(2016-)",
	// "(2016-2019)", "[2016]", and "v2016" or "Vol. 2016" as comic apps write it.
	beganRe = regexp.MustCompile(`(?i)[(\[]\s*((?:19|20)\d\d)\s*(?:[-–]\s*(?:(?:19|20)\d\d|present|now)?\s*)?[)\]]|\b(?:v|vol\.?|volume)\s*((?:19|20)\d\d)\b`)
	// "Low, Vol. 1": which volume of its own it is, which ComicVine doesn't say.
	volumeOfRe = regexp.MustCompile(`(?i)[\s,]*\b(?:v|vol\.?|volume)\s*\d+\b`)
)

// lookup is what to ask ComicVine about a series: its name without the year
// and other brackets, which would only be more words to match, and the year it
// began. The year in the folder's name comes before the files' own, which is
// often the year of one issue: named says it's the folder's. 0 when neither has
// one.
func lookup(s *store.Series) (name string, year int, named bool) {
	year = s.Year
	if m := beganRe.FindStringSubmatch(s.Name); m != nil {
		year, _ = strconv.Atoi(m[1] + m[2])
		named = true
	}
	name = parenRe.ReplaceAllString(beganRe.ReplaceAllString(s.Name, " "), " ")
	if without := volumeOfRe.ReplaceAllString(name, " "); NormalizeName(without) != "" {
		name = without
	}
	name = strings.TrimSpace(spaceRe.ReplaceAllString(name, " "))
	name = parse.ArticleFirst(name) // "Flash, The" is The Flash
	if name == "" {
		name = s.Name
	}
	return name, year, named
}

// NormalizeName lowercases, drops parenthesized groups ("(2016)") and
// volume suffixes ("Vol. 2", "v3"), makes letters plain (parse.Fold), and
// collapses punctuation/whitespace. A number and the
// letters beside it are two words (parse.SplitNumbers). "&" and "+" between names are "and"
// (parse.Joined). It leaves out a leading The, as people do in the names of folders.
func NormalizeName(s string) string {
	s = spelled(s)
	if rest := strings.TrimPrefix(s, "the "); rest != "" {
		return rest
	}
	return s
}

// spelled is NormalizeName with the The.
func spelled(s string) string {
	s = parse.Fold(s)
	s = parenRe.ReplaceAllString(s, " ")
	s = volRe.ReplaceAllString(s, " ")
	s = parse.ArticleFirst(strings.TrimSpace(s))
	s = strings.ToLower(parse.InFull(s)) // "Dr. Strange" is Doctor Strange
	s = parse.Joined(s)
	s = punctRe.ReplaceAllString(s, " ")
	s = parse.SplitNumbers(s) // "2000AD" is 2000 AD
	return spaceRe.ReplaceAllString(strings.TrimSpace(s), " ")
}

// NormalizeIssueNumber gives a comic's number and ComicVine's one form: "004" is
// "4", and "½" is "0.5".
func NormalizeIssueNumber(s string) string { return parse.NormalizeNumber(s) }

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
	return Facts{Name: v.Name, Year: v.StartYear, Issues: v.CountOfIssues, Publisher: v.Publisher, Books: Books(v.Description), Aliases: v.Aliases}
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
	facts := make([]Facts, len(results))
	for i, v := range results {
		facts[i] = volumeFacts(v)
	}
	w = w.settled(facts)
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
	if v, ok := booksOf(w, list); ok {
		return MatchDecision{Auto: true, Volume: v}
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
	if NormalizeName(w.Name) == "" || w.Mixed {
		return false
	}
	// Vol. 2 of a series isn't its issue 2, whose title it would be given.
	if w.Collected && !parse.ParseFile(list[0].Name).IsCollection {
		return false
	}
	// A French Saga isn't Image's, whose titles it would be given.
	if w.Language != "" && !w.own(list[0].Publisher) ||
		w.Language == "" && w.foreign() && !metadata.ReprintPublisher(list[0].Publisher) {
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
	if volumeFacts(list[0]).aliased(w.Name) {
		return sureOfAlias(w, list)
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
		if !ahead || rival(w, list[0], v) || aliasRival(w, list[0], v) {
			return false
		}
	}
	return true
}

// sureOfAlias is sure for a first volume that has the name only among its others.
// Then all the rest has to agree, and nothing else may have the name in any way.
func sureOfAlias(w Wanted, list []comicvine.Volume) bool {
	v := list[0]
	if w.Year == 0 || v.StartYear == 0 || w.Year-v.StartYear > 1 || v.StartYear-w.Year > 1 || v.CountOfIssues < w.Issues {
		return false
	}
	if w.Publisher != "" && v.Publisher != "" && !samePublisher(w.Publisher, v.Publisher) || metadata.ReprintPublisher(v.Publisher) && !w.foreign() {
		return false
	}
	if Books(v.Description) && !w.Collected {
		return false
	}
	return !slices.ContainsFunc(list[1:], func(o comicvine.Volume) bool {
		return nameScore(w.Name, o.Name) == scoreExactName || volumeFacts(o).aliased(w.Name)
	})
}

// aliasRival is whether v, which has the name among its others, could be meant
// though first is called that: the year in the folder's name is v's and not first's.
func aliasRival(w Wanted, first, v comicvine.Volume) bool {
	return w.YearNamed && volumeFacts(v).aliased(w.Name) && v.StartYear == w.Year && first.StartYear != w.Year && nearEnough(w, v)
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

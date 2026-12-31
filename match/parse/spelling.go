package parse

import (
	"regexp"
	"strings"
)

var (
	numberLetterRe = regexp.MustCompile(`(\p{N})(\p{L})`)
	letterNumberRe = regexp.MustCompile(`(\p{L})(\p{N})`)
	// Only what is short enough to be written as one: "2000 AD", not "100 Bullets".
	numberShortRe = regexp.MustCompile(`(^|\s)(\p{N}+)[\s-]+(\p{L}{1,2})(\s|$)`)
	shortNumberRe = regexp.MustCompile(`(^|\s)(\p{L})[\s-]+(\p{N}+)(\s|$)`)
	ordinalRe     = regexp.MustCompile(`(?i)\b\d+(?:st|nd|rd|th|s)\b`)
)

// Titles people shorten: "Dr. Strange", "Mr. Miracle". Only before another word,
// since Mulholland Dr. is a drive.
var (
	shortRe = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}.'’])(dr|mr|vol)(?:\.\s*|\s+)([\p{L}\p{N}])`)
	longRe  = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}.'’])(doctor|mister)\s+([\p{L}\p{N}])`)
	inFull  = map[string]string{"dr": "Doctor", "mr": "Mister", "vol": "Volume"}
	inShort = map[string]string{"doctor": "Dr.", "mister": "Mr."}
)

func reworded(s string, re *regexp.Regexp, words map[string]string) string {
	return re.ReplaceAllStringFunc(s, func(all string) string {
		m := re.FindStringSubmatch(all)
		return m[1] + words[strings.ToLower(m[2])] + " " + m[3]
	})
}

// InFull is a title with Dr., Mr. and Vol. written out.
func InFull(title string) string { return reworded(title, shortRe, inFull) }

// SplitNumbers puts a space between a number and the letters beside it, which
// people write both ways: "2000AD" and "2000 AD".
func SplitNumbers(s string) string {
	return letterNumberRe.ReplaceAllString(numberLetterRe.ReplaceAllString(s, "$1 $2"), "$1 $2")
}

// OtherSpellings are other ways a title may be written, to ask for one that wasn't
// found: with Doctor for Dr. or the other way, with its joiners the other way, its number apart from the letters or
// joined to them, and without accents. The likeliest comes first.
func OtherSpellings(title string) []string {
	var out []string
	add := func(s string) {
		if s != "" && !strings.EqualFold(s, title) {
			out = append(out, s)
		}
	}
	if full := InFull(title); full != title {
		add(full)
	} else {
		add(reworded(title, longRe, inShort))
	}
	add(OtherJoiner(title))
	if !ordinalRe.MatchString(title) {
		if split := SplitNumbers(title); split != title {
			add(split)
		} else {
			add(shortNumberRe.ReplaceAllString(numberShortRe.ReplaceAllString(title, "$1$2$3$4"), "$1$2$3$4"))
		}
	}
	if plain := Fold(title); plain != strings.ToLower(title) {
		add(plain)
	}
	return out
}

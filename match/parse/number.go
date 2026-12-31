package parse

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var (
	numExtRe  = regexp.MustCompile(`(?i)\.(cbz|cbr|cb7|cbt|pdf|epub)$`)
	numVolRe  = regexp.MustCompile(`(?i)\b(?:v|vol\.?|volume)\s*\d+\b`)
	numHashRe = regexp.MustCompile(`#\s*(\d+(?:\.\d+)?)`)
	numAnyRe  = regexp.MustCompile(`\d{1,4}(?:\.\d+)?`)
	// "3 of 6" is number 3.
	numOfRe = regexp.MustCompile(`(?i)(\d)\s+of\s+\d+\b`)
	// "Batman 125 - Part 2".
	numDashRe = regexp.MustCompile(`\s(\d{1,4}(?:\.\d+)?)\s+[-–]\s`)
	numLastRe = regexp.MustCompile(`\s(\d{1,4}(?:\.\d+)?)\s*$`)
)

// IssueNumber is the issue number a comic's file name gives, without leading
// zeros, or "". series is what its folder is called, "" when that says nothing:
// a number in the series' own title ("100 Bullets", "52", "Blade Runner 2049")
// isn't the issue's.
//
// sure is false when the name has several numbers and this is the likeliest:
// what the comic's own details say goes first then.
func IssueNumber(filename, series string) (number string, sure bool) {
	s := numExtRe.ReplaceAllString(filename, "")
	s = tagRe.ReplaceAllString(s, " ")
	s = numVolRe.ReplaceAllString(s, " ")
	if m := numHashRe.FindStringSubmatch(s); m != nil {
		return TrimNumber(m[1]), true
	}
	s = numOfRe.ReplaceAllString(s, "$1")
	if rest, ok := afterTitle(s, ParseFolder(series).Series); ok {
		s = rest
	}
	nums := numAnyRe.FindAllString(s, -1)
	switch len(nums) {
	case 0:
		return "", false
	case 1:
		return TrimNumber(nums[0]), true
	}
	padded := ""
	for _, n := range nums {
		if len(n) > 1 && n[0] == '0' && n[1] != '.' {
			if padded != "" { // "Saga 01-06"
				return "", false
			}
			padded = n
		}
	}
	if padded != "" {
		return TrimNumber(padded), true
	}
	if m := numDashRe.FindAllStringSubmatch(s, -1); len(m) == 1 {
		return TrimNumber(m[0][1]), false
	}
	if m := numLastRe.FindStringSubmatch(s); m != nil && !isFourDigitYear(m[1]) {
		return TrimNumber(m[1]), false
	}
	return "", false
}

// afterTitle returns what follows title at the start of name, when the title
// has a number in it. Only letters and digits are compared, word by word. A
// title that ends in a number with a leading zero is a folder named after one
// issue ("Batman 001").
func afterTitle(name, title string) (rest string, ok bool) {
	words := Words(title)
	if len(words) == 0 || !strings.ContainsAny(title, "0123456789") {
		return "", false
	}
	if last := words[len(words)-1]; len(last) > 1 && last[0] == '0' && numAnyRe.FindString(last) == last {
		return "", false
	}
	rest = name
	for _, w := range words {
		rest = strings.TrimLeftFunc(rest, notWord)
		end := strings.IndexFunc(rest, notWord)
		if end < 0 {
			end = len(rest)
		}
		if !strings.EqualFold(rest[:end], w) {
			return "", false
		}
		rest = rest[end:]
	}
	return rest, true
}

func notWord(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) }

// Words are the words of a title in lower case, without punctuation.
func Words(title string) []string { return strings.FieldsFunc(strings.ToLower(title), notWord) }

// TrimNumber strips leading zeros while keeping decimals intact
// ("004" → "4", "012.5" → "12.5", "0" → "0").
func TrimNumber(s string) string {
	whole, frac, dot := strings.Cut(s, ".")
	if whole = strings.TrimLeft(whole, "0"); whole == "" {
		whole = "0"
	}
	if dot {
		return whole + "." + frac
	}
	return whole
}

// BareNumber reports whether a file name is only a number ("052.cbz"), so that
// it says nothing of the series.
func BareNumber(filename string) bool {
	s := strings.TrimSpace(tagRe.ReplaceAllString(strings.TrimSuffix(filename, filepath.Ext(filename)), " "))
	return s != "" && numAnyRe.FindString(s) == s
}

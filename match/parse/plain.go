package parse

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Names are written in many ways: "Saga_001_(2012)", "Saga.001.2012.Digital",
// "Batman 025 2017-06-07", "Naruto v01c003", "Asterix - T01 - Asterix le
// Gaulois". plain makes them all "Saga 001", so that the rest of this package
// reads one.

// A year that can be a comic's: the 2049 of "Blade Runner 2049" isn't one.
const yearPart = `(19\d{2}|20[0-3]\d)`

var (
	dateRes = []*regexp.Regexp{
		regexp.MustCompile(`\b` + yearPart + `[-. ](?:0[1-9]|1[0-2])[-. ](?:0[1-9]|[12]\d|3[01])\b`),
		regexp.MustCompile(`\b` + yearPart + `-(?:0[1-9]|1[0-2])\b`),
		regexp.MustCompile(`\b(?:0[1-9]|[12]\d|3[01])[-.](?:0[1-9]|[12]\d|3[01])[-.]` + yearPart + `\b`),
		regexp.MustCompile(`\b` + yearPart + `(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\b`),
	}
	// "001.2012" is a number and a year, not a fraction.
	dotYearRe = regexp.MustCompile(`(\d)\.` + yearPart + `\b`)
	// "025 2017", "v02 2013": a year right after the number.
	numYearRe = regexp.MustCompile(`(?i)(?:^|[\s#])(?:(-?\d{1,4}(?:\.\d+)?½?(?:\.?[a-z]{1,6})?|½)|(?:v|vol\.?|volume)\s*\d{1,3})\s+(?:[-–]\s+)?` + yearPart + `(?:\s|$)`)
	// What a download adds after the year, when it's in no brackets.
	downloadRe = regexp.MustCompile(`(?i)^\s*(?:digital|webrip|web-?dl|c2c|scan|retail|hybrid)\b.*$`)
	joinedRe   = regexp.MustCompile(`(?i)\b(v\d{1,3})(c\d)`)
	tagVolRe   = regexp.MustCompile(`(?i)[(\[]\s*(v(?:ol\.?\s*)?\d{1,3})\s*[)\]]`)
	// How an album's number is written in French, German, Dutch and Spanish.
	albumRe = regexp.MustCompile(`(?i)(^|[\s-])(?:t(\d{2,3})|(tome|tomo|band|bd\.?|nr\.?|n[°º])\s*(\d{1,3}))\b`)
)

// Plain is a file name, without its ending, with spaces for underscores and for
// the dots of "Saga.001.2012", and without tags, dates, and words like "Tome".
func Plain(name string) string {
	s, _ := plain(name, "")
	return strings.TrimSpace(s)
}

// Reworded reports whether Plain changes more in a file's name than its tags:
// then versions before it could read it wrong.
func Reworded(filename string) bool {
	name := numExtRe.ReplaceAllString(filename, "")
	return Plain(name) != strings.TrimSpace(tagRe.ReplaceAllString(name, " "))
}

// plain is Plain for a comic of a series, whose title is left alone. year is one
// that the name has outside of "(2012)".
func plain(name, series string) (s string, year int) {
	name = numerals(strings.ReplaceAll(name, "_", " "))
	for _, tag := range tagRe.FindAllString(name, -1) {
		if _, y := blankDates(tag); y != 0 && year == 0 {
			year = y
		}
	}
	s = tagRe.ReplaceAllString(name, " ")
	inOne := !strings.ContainsAny(strings.TrimSpace(tagRe.ReplaceAllString(name, "")), " ")
	if m := tagVolRe.FindStringSubmatch(name); m != nil && numChapterRe.MatchString(s) && !numVolRe.MatchString(s) {
		s += " " + m[1] // "Naruto c003 (v01)"
	}
	s, y := blankDates(s)
	if year == 0 {
		year = y
	}
	if inOne {
		s = spaceDots(s)
	}
	s = dotYearRe.ReplaceAllString(s, "$1 $2")
	s = joinedRe.ReplaceAllString(s, "$1 $2")

	title := ParseFolder(series).Series
	inTitle := Words(title)
	s = albumRe.ReplaceAllStringFunc(s, func(all string) string {
		m := albumRe.FindStringSubmatch(all)
		for _, w := range inTitle {
			if w == Fold(strings.TrimRight(m[3], ".°º")) || w == "t"+m[2] {
				return all
			}
		}
		return m[1] + m[2] + m[4]
	})

	from := 0
	if title != "" {
		if rest, ok := afterTitle(s, title); ok {
			from = len(s) - len(rest)
		}
	}
	if m := numYearRe.FindStringSubmatchIndex(s[from:]); m != nil {
		at, end := from+m[4], from+m[5]
		number := ""
		if m[2] >= 0 {
			number = s[from+m[2] : from+m[3]]
		}
		after := strings.TrimLeft(s[end:], " ")
		if !isFourDigitYear(number) && (after == "" || after[0] < '0' || after[0] > '9') {
			if year == 0 {
				year, _ = strconv.Atoi(s[at:end])
			}
			s = s[:at] + strings.Repeat(" ", end-at) + downloadRe.ReplaceAllString(s[end:], "")
		}
	}
	// What a date or a year leaves: "Batman 25 - ".
	if cut := strings.TrimRight(s, " "); cut != s {
		s = strings.TrimRight(cut, " -–")
		if s == "" {
			s = cut
		}
	}
	return s, year
}

func blankDates(s string) (rest string, year int) {
	for _, re := range dateRes {
		if m := re.FindStringSubmatch(s); m != nil && year == 0 {
			year, _ = strconv.Atoi(m[1])
		}
		s = blank(s, re)
	}
	return s, year
}

// spaceDots makes spaces of the dots between words, but not of those in "12.5"
// "18.HU" and "S.H.I.E.L.D".
func spaceDots(s string) string {
	parts := strings.Split(s, ".")
	var b strings.Builder
	for i, p := range parts {
		b.WriteString(p)
		if i == len(parts)-1 {
			break
		}
		next := parts[i+1]
		letters := utf8.RuneCountInString(p) == 1 && utf8.RuneCountInString(next) == 1 && !digits(p) && !digits(next)
		fraction := digits(p) && digits(next) && len(next) < 3 && !isFourDigitYear(p) && !(i+2 < len(parts) && digits(parts[i+2]) && !isFourDigitYear(parts[i+2]))
		letters = letters || digits(p) && tieIn(next)
		if letters || fraction && (i == 0 || !digits(parts[i-1])) {
			b.WriteByte('.')
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func digits(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

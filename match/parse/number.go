package parse

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var (
	numExtRe  = regexp.MustCompile(`(?i)\.(cbz|cbr|cb7|cbt|pdf|epub)$`)
	numVolRe  = regexp.MustCompile(`(?i)\b(?:v|vol\.?|volume)\s*(\d+)\b`)
	numHashRe = regexp.MustCompile(`#\s*(\d+(?:\.\d+)?)`)
	numAnyRe  = regexp.MustCompile(`\d{1,4}(?:\.\d+)?`)
	// "3 of 6" is number 3, and so is "(3 of 6)".
	numOfRe      = regexp.MustCompile(`(?i)(\d{1,4})(\s+of\s+\d+)\b`)
	numOfParenRe = regexp.MustCompile(`(?i)[(\[]\s*(\d{1,4})\s+of\s+\d+\s*[)\]]`)
	// "Batman 125 - Part 2".
	numDashRe = regexp.MustCompile(`\s(\d{1,4}(?:\.\d+)?)\s+[-–]\s`)
	numLastRe = regexp.MustCompile(`\s(\d{1,4}(?:\.\d+)?)\s*$`)
	// "Saga 01-06", "Saga 001 - 006": several issues in one file.
	numRangeRe = regexp.MustCompile(`\d[-–]\d|\b0\d+\s*[-–]\s*0\d`)
	// "Naruto v01 c003".
	numChapterRe = regexp.MustCompile(`(?i)\s(?:c|ch\.?\s*|chapter\s*)(\d{1,4}(?:\.\d+)?)\b`)
)

// Number is the number a comic's file name gives.
type Number struct {
	Value string // without leading zeros, "" for none
	// Sure is false when the name has several numbers and this is the
	// likeliest, or when it is a volume's: what the comic's own details say
	// goes first then.
	Sure bool
	// Volume: the name has no issue number, and this is the volume's ("Saga v02").
	Volume bool
}

// ReadNumber is the one place that reads a number from a file name, for the
// list and, through ParseFileIn, for the matcher. series is what the comic's
// folder is called (see SeriesTitle), "" when that says nothing: a number in
// the series' own title ("100 Bullets", "52", "Blade Runner 2049") isn't the
// issue's.
func ReadNumber(filename, series string) Number {
	name := numExtRe.ReplaceAllString(filename, "")
	s, _ := plain(name, series)
	if f, ok := findNumber(s, series); ok {
		return Number{Value: TrimNumber(f.raw), Sure: f.sure}
	}
	if m := numVolRe.FindStringSubmatch(s); m != nil && !isFourDigitYear(m[1]) {
		return Number{Value: TrimNumber(m[1]), Volume: true}
	}
	if m := numOfParenRe.FindStringSubmatch(name); m != nil {
		return Number{Value: TrimNumber(m[1]), Sure: true}
	}
	return Number{}
}

// IssueNumber is ReadNumber's number, and whether it is sure.
func IssueNumber(filename, series string) (number string, sure bool) {
	n := ReadNumber(filename, series)
	return n.Value, n.Sure
}

// found is a number and where it is in a name.
type found struct {
	raw        string // as written: "024"
	start, end int
	sure       bool
	plain      bool // it can't be a number in the title, whatever that is
}

// blank replaces what re matches by as many spaces, so that places in s stay.
func blank(s string, re *regexp.Regexp) string {
	return re.ReplaceAllStringFunc(s, func(m string) string { return strings.Repeat(" ", len(m)) })
}

func padded(n string) bool { return len(n) > 1 && n[0] == '0' && n[1] != '.' }

// findNumber finds the issue's number in a name without its ending and tags.
func findNumber(s, series string) (found, bool) {
	var of []int
	group := func(m []int, sure bool) (found, bool) {
		raw := s[m[2]:m[3]]
		plain := padded(raw) || of != nil && of[2] == m[2] || strings.HasSuffix(strings.TrimRight(s[:m[2]], " "), "#")
		if d := numDashRe.FindAllStringSubmatchIndex(s, -1); len(d) == 1 && d[0][2] == m[2] {
			plain = true
		}
		return found{raw, m[2], m[3], sure, plain}, true
	}
	vols := numVolRe.FindAllStringIndex(s, -1)
	s = blank(s, numVolRe)
	if m := numHashRe.FindStringSubmatchIndex(s); m != nil {
		return group(m, true)
	}
	if of = numOfRe.FindStringSubmatchIndex(s); of != nil {
		s = s[:of[4]] + strings.Repeat(" ", of[5]-of[4]) + s[of[5]:]
	}
	from := 0
	titled := false // the name starts with the series' title
	if title := ParseFolder(series).Series; title != "" {
		if rest, ok := afterTitle(s, title); ok {
			titled = true
			if strings.ContainsAny(title, "0123456789") {
				from = len(s) - len(rest)
			}
		}
	}
	var nums [][]int // like FindStringSubmatchIndex, the number as group 1
	for _, m := range numAnyRe.FindAllStringIndex(s[from:], -1) {
		m = []int{0, 0, m[0] + from, m[1] + from}
		nums = append(nums, m)
	}
	if len(nums) == 0 {
		return found{}, false
	}
	text := func(m []int) string { return s[m[2]:m[3]] }
	if len(vols) > 0 {
		// Beside a volume only a number that can't be anything else is the
		// issue's: "Batman v2 755", "Naruto v01 c003", "Batman 024 v2".
		last := vols[len(vols)-1][1]
		if m := nums[len(nums)-1]; m[2] > last && strings.TrimSpace(s[last:m[2]]+s[m[3]:]) == "" && !isFourDigitYear(text(m)) {
			return group(m, true)
		}
		if m := numChapterRe.FindStringSubmatchIndex(s); m != nil {
			return group(m, true)
		}
		var pad []int
		for _, m := range nums {
			if padded(text(m)) {
				if pad != nil {
					return found{}, false
				}
				pad = m
			}
		}
		if pad == nil || numRangeRe.MatchString(s[from:]) {
			return found{}, false
		}
		return group(pad, true)
	}
	if len(nums) == 1 {
		return group(nums[0], true)
	}
	if numRangeRe.MatchString(s[from:]) {
		return found{}, false
	}
	var pads [][]int
	for _, m := range nums {
		if padded(text(m)) {
			pads = append(pads, m)
		}
	}
	if len(pads) == 1 {
		return group(pads[0], true)
	}
	// "Batman 24 Every Epilogue Part 2" in "Batman".
	if titled {
		title := ParseFolder(series).Series
		rest, _ := afterTitle(s, title)
		at := len(s) - len(strings.TrimLeftFunc(rest, notWord))
		if m := nums[0]; m[2] == at && !isFourDigitYear(text(m)) {
			return group(m, false)
		}
	}
	if of != nil {
		return group([]int{0, 0, of[2], of[3]}, true)
	}
	if m := numChapterRe.FindStringSubmatchIndex(s); m != nil && m[2] >= from {
		return group(m, true)
	}
	if m := numDashRe.FindAllStringSubmatchIndex(s[from:], -1); len(m) == 1 {
		return group([]int{0, 0, m[0][2] + from, m[0][3] + from}, false)
	}
	if m := numLastRe.FindStringSubmatchIndex(s[from:]); m != nil && !isFourDigitYear(s[from:][m[2]:m[3]]) {
		return group([]int{0, 0, m[2] + from, m[3] + from}, false)
	}
	return found{}, false
}

// SeriesTitle is what to pass for a folder's name: that, or "" when its
// comics are named with only a number. Then "52.cbz" in "52" is number 52.
func SeriesTitle(folder string, filenames []string) string {
	bare := 0
	for _, f := range filenames {
		if BareNumber(f) {
			bare++
		}
	}
	if bare > 1 {
		return ""
	}
	return folder
}

// afterTitle returns what follows title at the start of name. Only letters and
// digits are compared, word by word, in their plain form. A title that ends in a
// number with a leading zero can be a folder named after one issue ("Batman
// 001"): then it counts only when another number follows ("James Bond 007 012").
// "Sandman, The" is also followed in "The Sandman 001" and "Sandman 001".
func afterTitle(name, title string) (rest string, ok bool) {
	if rest, ok = afterWords(name, Words(title)); ok {
		return rest, true
	}
	if the := ArticleFirst(title); the != title {
		words := Words(the)
		if rest, ok = afterWords(name, words); !ok && len(words) > 1 {
			rest, ok = afterWords(name, words[1:])
		}
	}
	return rest, ok
}

func afterWords(name string, words []string) (rest string, ok bool) {
	if len(words) == 0 {
		return "", false
	}
	rest = name
	for _, w := range words {
		rest = strings.TrimLeftFunc(rest, notWord)
		end := strings.IndexFunc(rest, notWord)
		if end < 0 {
			end = len(rest)
		}
		if Fold(rest[:end]) != w {
			return "", false
		}
		rest = rest[end:]
	}
	if last := words[len(words)-1]; padded(last) && numAnyRe.FindString(last) == last && !numAnyRe.MatchString(rest) {
		return "", false
	}
	return rest, true
}

func notWord(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) }

// Words are the words of a title in plain lowercase letters, without punctuation.
func Words(title string) []string { return strings.FieldsFunc(Fold(title), notWord) }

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

// IssueFolder is a folder named after the one issue in it: "Saga 001 (2012)".
type IssueFolder struct {
	Series string
	Number string // without leading zeros
	Year   int
	// Plain: written so that it can't be part of the title ("001", "#1"), as
	// the 51 of "Area 51" is.
	Plain bool
}

// ParseIssueFolder reads the name of such a folder. ok is false for any other:
// a volume, a collected edition, an annual, one that ends in a year.
func ParseIssueFolder(name string) (f IssueFolder, ok bool) {
	p := ParseFile(name + ".cbz")
	if p.Number == "" || p.Format != "" || isFourDigitYear(p.Number) || volRe.MatchString(strings.ReplaceAll(name, "_", " ")) {
		return f, false
	}
	s, _ := plain(name, "")
	n, at := findNumber(s, "")
	if !at || !n.sure && !n.plain || !strings.ContainsFunc(p.Series, unicode.IsLetter) || TrimNumber(n.raw) != TrimNumber(p.Number) {
		return f, false
	}
	return IssueFolder{Series: p.Series, Number: TrimNumber(p.Number), Year: p.Year, Plain: n.plain}, true
}

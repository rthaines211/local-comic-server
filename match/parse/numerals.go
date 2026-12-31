package parse

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Numbers that aren't just digits: "-1", "½", "1,000,000", "1A", "18.HU",
// "第01巻". numerals writes them in one way, and numbersIn finds them.

const half = "½"

var (
	// "½" with one of the slashes a file name can have.
	halfRe = regexp.MustCompile(`\b1[∕⁄／]2\b`)
	// "#1,000", and "1,000" and "1,000,000" at the end of a name.
	commaRe = regexp.MustCompile(`((?:^|[\s#])[1-9]\d{0,2}(?:,\d{3})+)(\s*(?:[(\[].*)?$)|(#\s*[1-9]\d{0,2}(?:,\d{3})+\b)`)
	minusRe = regexp.MustCompile(`(?i)(^|\s)#?minus\s+(?:0*1|one)\b`)
	// Marvel's issues -1 are all from July 1997. In other years the - of
	// "Batman -001" only parts the title from the number.
	minusPadRe = regexp.MustCompile(`(^|\s)-0+1(\s.*\b1997\b)`)

	volumesRe = regexp.MustCompile(`第?\s*(\d{1,3})\s*[-~〜～–]\s*第?(\d{1,3})\s*[巻卷集冊册권]`)
	allOfRe   = regexp.MustCompile(`全\s*\d+\s*[巻卷集冊册권]`)
	volumeRe  = regexp.MustCompile(`第?\s*(\d{1,3})\s*[巻卷集冊册권]`)
	chapterRe = regexp.MustCompile(`第?\s*(\d{1,4}(?:\.\d+)?)\s*[話话回章화]`)
	issueRe   = regexp.MustCompile(`第?\s*(\d{1,4})\s*[号號期호]`)
)

// numerals writes the numbers in a name as the rest of this package reads them.
func numerals(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		ascii = ascii && s[i] < utf8.RuneSelf
	}
	if !ascii {
		s = strings.Map(func(r rune) rune {
			switch {
			case r >= '０' && r <= '９':
				return r - '０' + '0'
			case r == '−':
				return '-'
			}
			return r
		}, s)
		s = halfRe.ReplaceAllString(s, half)
		s = allOfRe.ReplaceAllString(s, " ")
		s = volumesRe.ReplaceAllString(s, " $1-$2 ")
		s = volumeRe.ReplaceAllString(s, " v$1 ")
		s = chapterRe.ReplaceAllString(s, " c$1 ")
		s = issueRe.ReplaceAllString(s, " #$1 ")
	}
	s = commaRe.ReplaceAllStringFunc(s, func(all string) string {
		m := commaRe.FindStringSubmatch(all)
		return strings.ReplaceAll(m[1]+m[3], ",", "") + m[2]
	})
	s = minusRe.ReplaceAllString(s, "$1#-1")
	return minusPadRe.ReplaceAllString(s, "$1#-1$2")
}

// numbersIn finds the numbers in s, each as FindStringSubmatchIndex gives one
// that is group 1. Longer ones than four digits aren't issues', but for one
// million and what comes after a "#".
func numbersIn(s string) [][]int {
	var out [][]int
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], half) {
			out = append(out, []int{i, i + len(half), i, i + len(half)})
			i += len(half)
			continue
		}
		if !digit(s, i) {
			i++
			continue
		}
		start, end := i, i
		for digit(s, end) {
			end++
		}
		whole := s[start:end]
		if end+1 < len(s) && s[end] == '.' && digit(s, end+1) {
			for end++; digit(s, end); end++ {
			}
		} else if strings.HasPrefix(s[end:], half) {
			end += len(half)
		} else if r, _ := utf8.DecodeLastRuneInString(s[:start]); !unicode.IsLetter(r) {
			end += suffixLen(whole, s[end:])
		}
		i = end
		before := s[:start]
		if strings.HasSuffix(before, "-") {
			// "#-1" is minus one, and so is "Batman -1", but not "Batman-1",
			// "Batman - 1" and "Batman -2".
			b := before[:start-1]
			if strings.HasSuffix(b, "#") || (b == "" || b[len(b)-1] == ' ') && s[start:end] == "1" && (end == len(s) || s[end] == ' ') {
				before = b
				start--
			}
		}
		if len(whole) > 4 && strings.TrimLeft(whole, "0") != "1000000" &&
			!(len(whole) < 8 && strings.HasSuffix(strings.TrimRight(before, " "), "#")) {
			continue
		}
		out = append(out, []int{start, end, start, end})
	}
	return out
}

func digit(s string, i int) bool { return i < len(s) && s[i] >= '0' && s[i] <= '9' }

// allNumber reports whether s is one number and nothing else.
func allNumber(s string) bool {
	n := numbersIn(s)
	return len(n) == 1 && n[0][2] == 0 && n[0][3] == len(s)
}

// beforeDash finds the numbers in s[from:] that a dash follows: "Batman 125 -
// Part 2".
func beforeDash(s string, from int) (out [][]int) {
	for _, m := range numbersIn(s) {
		after := strings.TrimLeft(s[m[3]:], " ")
		if m[2] > from && s[m[2]-1] == ' ' && len(after) < len(s)-m[3] &&
			(strings.HasPrefix(after, "- ") || strings.HasPrefix(after, "– ")) {
			out = append(out, m)
		}
	}
	return out
}

// lastNumber is the number that ends s, in the form of numRe, which also takes
// any letters after it.
func lastNumber(s string) []int {
	if n := numbersIn(s); len(n) > 0 {
		m := n[len(n)-1]
		at := m[2]
		if at > 0 && s[at-1] == '#' {
			at--
		}
		if strings.TrimSpace(s[m[3]:]) == "" && (at == 0 || s[at-1] == ' ') {
			return []int{max(at-1, 0), len(s), m[2], m[3]}
		}
	}
	return numRe.FindStringSubmatchIndex(s)
}

var (
	// The issues of a series that belong to an event: "18.HU" of Fearless
	// Avengers, "1.MU" of Amazing Spider-Man.
	tieIns = map[string]bool{"AU": true, "HU": true, "MU": true, "NOW": true, "INH": true, "LR": true, "BEY": true,
		"DEATHS": true, "DH": true, "EH": true, "IH": true, "IW": true, "SW": true, "WS": true}
	// Capitals after a number that are something else.
	notSuffix = map[string]bool{"ST": true, "ND": true, "RD": true, "TH": true, "AD": true, "BC": true, "AM": true, "PM": true,
		"CM": true, "MM": true, "KM": true, "KG": true, "HD": true, "PX": true, "KB": true, "MB": true, "GB": true,
		"HC": true, "GN": true, "SC": true, "OGN": true, "TPB": true, "DPI": true, "FPS": true,
		"CBZ": true, "CBR": true, "CBT": true, "PDF": true, "II": true, "III": true, "IV": true}
)

func tieIn(s string) bool { return tieIns[s] }

// suffixLen is how much of s, which comes right after whole, belongs to the
// number: "A" of 1A, "AU" of 1AU, ".HU" of 18.HU.
func suffixLen(whole, s string) int {
	dot := strings.HasPrefix(s, ".")
	word := strings.TrimPrefix(s, ".")
	if end := strings.IndexFunc(word, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) }); end >= 0 {
		word = word[:end]
	}
	upper := word != "" && strings.Trim(word, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == ""
	n := len(word)
	switch {
	case tieIn(word):
	case n == 1 && !dot:
		if !upper && (word[0] < 'a' || word[0] > 'f') {
			return 0
		}
		switch whole + strings.ToUpper(word) { // 3D and 4K are no variants
		case "2D", "3D", "2K", "4K", "8K":
			return 0
		}
		if word == "P" && len(whole) > 2 && whole[0] != '0' { // 1080P
			return 0
		}
	case (n == 2 || n == 3) && upper && !notSuffix[word]:
	default:
		return 0
	}
	if dot {
		n++
	}
	return n
}

// TrimNumber strips leading zeros and keeps the rest ("004" → "4", "012.5" →
// "12.5", "0" → "0", "001A" → "1A", "-01" → "-1").
func TrimNumber(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "0"
	}
	sign := ""
	if len(s) > 1 && s[0] == '-' && (digit(s, 1) || s[1] == '.') {
		sign, s = "-", s[1:]
	}
	s = strings.TrimLeft(s, "0")
	if !digit(s, 0) && !strings.HasPrefix(s, half) {
		s = "0" + s
	}
	return sign + s
}

// NormalizeNumber gives a number the form to compare it in, so that "001" is
// "1", "½" is "0.5" and "18.HU" is "18HU". It isn't for show.
func NormalizeNumber(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if s == "1/2" {
		s = half
	}
	if whole, ok := strings.CutSuffix(s, half); ok {
		s = strings.TrimSpace(whole) + ".5"
	}
	if s[0] == '-' || s[0] == '.' || digit(s, 0) {
		s = TrimNumber(s)
	}
	if whole, more, ok := strings.Cut(s, "."); ok && more != "" && unicode.IsLetter(rune(more[0])) {
		s = whole + more
	}
	return strings.ToUpper(s)
}

var variantRe = regexp.MustCompile(`^(\d+)[A-Z]$`)

// ByNumber looks a comic's number up in upstream issues by NormalizeNumber. A
// variant cover, 1A, is issue 1 where there is no 1A.
func ByNumber[T any](byNumber map[string]T, number string) (T, bool) {
	number = NormalizeNumber(number)
	v, ok := byNumber[number]
	if !ok {
		v, ok = byNumber[WithoutVariant(number)]
	}
	return v, ok
}

// WithoutVariant is a normalized number without the letter of a variant cover.
func WithoutVariant(number string) string {
	if m := variantRe.FindStringSubmatch(number); m != nil {
		return m[1]
	}
	return number
}

// TagNumber is an issue number from a comic's own details as it is shown: "004"
// is "4" and "1/2" is "½". Anything that is no number stays.
func TagNumber(s string) string {
	s = strings.TrimSpace(s)
	if s == "1/2" {
		return half
	}
	if n := strings.TrimSpace(numerals(s)); allNumber(n) || n != "" && n[0] == '-' && allNumber(n[1:]) {
		return TrimNumber(n)
	}
	return s
}

var numberPartRe = regexp.MustCompile(`^-?\d+(?:\.\d+)?`)

// NameOrTag is the number of a comic whose file name gives name, and whose own
// details give tag, both "" for none. The details go first, unless they only lack
// the letters of the name (1 for "1A"), or give what apps put for "not known".
func NameOrTag(name Number, tag string) string {
	n, t := NormalizeNumber(name.Value), NormalizeNumber(tag)
	switch {
	case t == "" || n == t || n != "" && numberPartRe.FindString(n) == t:
		return name.Value
	case n == "" || !name.Sure:
		return tag
	case !allNumber(t) || t == "0" || t == "-1" && n != "1" || isFourDigitYear(t):
		return name.Value
	}
	return tag
}

// ReadInPart reports whether number is what versions before numbersIn read in a
// name that says more: "1" or nothing for "1A", "-1", "1½" and "1,000".
func ReadInPart(number, filename, series string) bool {
	now, _ := IssueNumber(filename, series)
	name := numExtRe.ReplaceAllString(filename, "")
	whole := now != "" && strings.Trim(now, "0123456789.") == ""
	switch {
	case now == number || now == "" || whole && now != "1000000" && numerals(name) == name:
		return false
	case number == "" || number == strings.TrimPrefix(numberPartRe.FindString(now), "-"):
		return true
	}
	return len(now) > 3 && whole && (number == "0" || number == "1" || strings.HasPrefix(now, number+"0"))
}

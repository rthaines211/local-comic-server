package parse

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Letters that aren't a plain one with an accent on it.
var plainLetters = strings.NewReplacer(
	"ł", "l", "ø", "o", "ß", "ss", "œ", "oe", "æ", "ae", "đ", "d", "ð", "d", "þ", "th", "ı", "i", "ħ", "h", "ŧ", "t", "ŋ", "n", "ĳ", "ij",
	"’", "'", "‘", "'", "ʼ", "'",
)

// Fold is a name as people type it: in lower case and with plain letters, so
// that "Astérix", "Łódź", "Œdipus" and "Tōkyō" are found as "asterix", "lodz",
// "oedipus" and "tokyo". Compare two folded names, never show one.
//
// Only accents on Latin and Greek letters go. In other scripts a mark makes
// another letter: "が" isn't "か".
func Fold(s string) string {
	s = strings.ToLower(s)
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return s
	}
	var b strings.Builder
	plain := false // the letter before is Latin or Greek
	for _, r := range norm.NFD.String(plainLetters.Replace(s)) {
		if unicode.Is(unicode.Mn, r) {
			if plain {
				continue
			}
		} else {
			plain = unicode.In(r, unicode.Latin, unicode.Greek)
		}
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

// "Sandman, The", "Schtroumpfs, Les", "Incal, L'".
var articleLastRe = regexp.MustCompile(`(?i)^(.*\S)\s*,\s*(the|an?|les?|la|l['’]|der|die|das|el|los|las|il|lo|gli|de|het)\s*$`)

// ArticleFirst is a title with its article where it is said: "The Sandman" for
// "Sandman, The". Any other title stays as it is.
func ArticleFirst(title string) string {
	m := articleLastRe.FindStringSubmatch(title)
	if m == nil {
		return title
	}
	if strings.HasSuffix(m[2], "'") || strings.HasSuffix(m[2], "’") {
		return m[2] + m[1]
	}
	return m[2] + " " + m[1]
}

package metadata

import (
	"path/filepath"
	"regexp"
	"strings"
)

// International houses that reprint US comics with identical digital pages.
// A first-page hash pointing into one of these volumes is a doppelgänger, not
// a match: the AXM case was a US #37 whose page hash the corpus attributed to
// Panini España's reprint #20. Hash hits on these publishers are ignored so
// pass 2 can bind the file by number into the volume the folder actually is.
//
// ponytail: curated by hand from the dump's publisher list; extend it when a
// new reprint house shows up in the ambiguous queue.
var reprintPrefixes = []string{
	"Panini",
	"Semic",
	"TM-Semic",
	"Egmont",
	"Glénat",
	"Glenat",
	"Planeta",
	"Grupo Planeta",
	"Ivrea",
	"Editorial Televisa",
	"Editorial Panini",
	"ECC Ediciones",
	"Cross Cult",
	"Bao Publishing",
	"SaldaPress",
	"Vestron",
	"Moztros",
	"Atlantic Förlag",
}

var reprintExact = map[string]bool{
	"Norma Editorial":      true,
	"Splitter":             true,
	"Delcourt":             true,
	"Urban Comics":         true,
	"Ediciones Zinco":      true,
	"Abril":                true,
	"Edizioni Star Comics": true,
	"RW Edizioni":          true,
	"Ovni Press":           true,
	"Salvat":               true,
}

// ReprintPublisher reports whether a publisher mostly reprints US comics in
// another language.
func ReprintPublisher(name string) bool {
	name = strings.TrimSpace(name)
	if reprintExact[name] {
		return true
	}
	for _, p := range reprintPrefixes {
		if len(name) >= len(p) && strings.EqualFold(name[:len(p)], p) {
			return true
		}
	}
	return false
}

var (
	// Signs of an edition in another language, in the brackets of a name or as
	// the French number their books: "Saga T01".
	bracketRe  = regexp.MustCompile(`\(([^)]*)\)|\[([^\]]*)\]`)
	languageRe = regexp.MustCompile(`(?i)^(?:fr|fra|vf|ger|deu|de|ita?|esp?|spa|por|pt|pt-br|nl|pol)$|` +
		`\b(?:french|fran[cç]aise?|german|deutsch|italiano?|spanish|espa[nñ]ol|castellano|portugu[eê]se?|dutch|polish)(?:\P{L}|$)`)
	tomeRe = regexp.MustCompile(`(?i)(?:^|\s)(?:T\d\d|tome\s*\d+)(?:\s|$)`)
)

// ForeignName is whether the name of a folder or file says that it is an edition in
// another language: "Saga (2012) (French)", "Saga T01.cbz".
func ForeignName(name string) bool {
	for _, m := range bracketRe.FindAllStringSubmatch(name, -1) {
		if in := strings.TrimSpace(m[1] + m[2]); languageRe.MatchString(in) || ReprintPublisher(in) {
			return true
		}
	}
	return tomeRe.MatchString(strings.TrimSuffix(name, filepath.Ext(name)))
}

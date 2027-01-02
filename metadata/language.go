package metadata

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Language is one that LCS can look for editions in.
type Language struct {
	Code string `json:"code"` // "de"
	Name string `json:"name"` // "German"
}

// Languages are all of them, by name.
var Languages = []Language{
	{"nl", "Dutch"}, {"fr", "French"}, {"de", "German"}, {"it", "Italian"}, {"pl", "Polish"},
	{"pt", "Portuguese"}, {"es", "Spanish"}, {"sv", "Swedish"},
}

// KnownLanguage is whether code is one of Languages.
func KnownLanguage(code string) bool {
	for _, l := range Languages {
		if l.Code == code {
			return true
		}
	}
	return false
}

// houses says which language a publisher's books are in: first by the country or the
// kind of word in its name, and then by the name. ComicVine has no language of a volume,
// so this is all there is. Panini Comics prints in many, and isn't here.
var houses = []struct {
	code string
	re   *regexp.Regexp
}{
	{"de", regexp.MustCompile(`(?i)\b(?:deutschland|germany|verlag)\b|verlag$`)},
	{"fr", regexp.MustCompile(`(?i)\b(?:france|[eé]ditions)(?:\P{L}|$)|(?:^|\P{L})éditions\b`)},
	{"es", regexp.MustCompile(`(?i)\b(?:espa[nñ]a|spain|m[eé]xico|argentina|ediciones)(?:\P{L}|$)`)},
	{"it", regexp.MustCompile(`(?i)\b(?:italia|italy|edizioni)\b`)},
	{"pt", regexp.MustCompile(`(?i)\b(?:brasil|brazil|portugal|editora)\b`)},
	{"pl", regexp.MustCompile(`(?i)\b(?:polska|poland|wydawnictwo)\b`)},
	{"nl", regexp.MustCompile(`(?i)\b(?:nederland|netherlands|uitgeverij)\b`)},
	{"sv", regexp.MustCompile(`(?i)\b(?:sverige|sweden)\b|förlag(?:et)?$`)},

	{"de", regexp.MustCompile(`(?i)^(?:cross cult|splitter|egmont ehapa|ehapa|reprodukt|carlsen|dino comics|tokyopop germany)\b`)},
	{"fr", regexp.MustCompile(`(?i)^(?:urban comics|delcourt|gl[eé]nat|dargaud|dupuis|casterman|le lombard|soleil|futuropolis|les humano[iï]des|bamboo|ankama|kana|pika|ki-oon|kurokawa|semic france)(?:\P{L}|$)`)},
	{"es", regexp.MustCompile(`(?i)^(?:ecc|norma editorial|(?:grupo )?planeta|ivrea|editorial televisa|ovni press|moztros|salvat|astiberri|milky way)(?:\P{L}|$)`)},
	{"it", regexp.MustCompile(`(?i)^(?:bao publishing|saldapress|star comics|sergio bonelli|bonelli|rizzoli|mondadori|j-pop)(?:\P{L}|$)`)},
	{"pt", regexp.MustCompile(`(?i)^(?:abril|devir|jbc)(?:\P{L}|$)`)},
	{"pl", regexp.MustCompile(`(?i)^(?:tm-semic|mucha comics|non stop comics)(?:\P{L}|$)`)},
}

// LanguageOf is the language a publisher's books are in, "" when its name doesn't say
// so, as for all that print in English.
func LanguageOf(publisher string) string {
	publisher = strings.TrimSpace(publisher)
	for _, h := range houses {
		if h.re.MatchString(publisher) {
			return h.code
		}
	}
	return ""
}

// named are the words for a language in the brackets of a name.
var named = []struct {
	code string
	re   *regexp.Regexp
}{
	{"en", regexp.MustCompile(`(?i)^(?:en|eng)$|\benglish\b`)},
	{"fr", regexp.MustCompile(`(?i)^(?:fr|fra|vf)$|\b(?:french|fran[cç]aise?)\b`)},
	{"de", regexp.MustCompile(`(?i)^(?:ger|deu|de)$|\b(?:german|deutsch)\b`)},
	{"it", regexp.MustCompile(`(?i)^ita?$|\bitaliano?\b`)},
	{"es", regexp.MustCompile(`(?i)^(?:esp?|spa)$|\b(?:spanish|espa[nñ]ol|castellano)\b`)},
	{"pt", regexp.MustCompile(`(?i)^(?:por|pt|pt-br)$|\bportugu[eê]se?\b`)},
	{"nl", regexp.MustCompile(`(?i)^nl$|\b(?:dutch|nederlands)\b`)},
	{"pl", regexp.MustCompile(`(?i)^pol$|\b(?:polish|polski)\b`)},
	{"sv", regexp.MustCompile(`(?i)^(?:sv|swe)$|\b(?:swedish|svenska)\b`)},
}

// NameLanguage is the language the name of a folder or file gives: "fr" for
// "Saga (2012) (French)" and "Saga T01.cbz", "en" for "Saga (English)", "" when it
// gives none.
func NameLanguage(name string) string {
	for _, m := range bracketRe.FindAllStringSubmatch(name, -1) {
		in := strings.TrimSpace(m[1] + m[2])
		for _, l := range named {
			if l.re.MatchString(in) {
				return l.code
			}
		}
		if code := LanguageOf(in); code != "" {
			return code
		}
	}
	if tomeRe.MatchString(strings.TrimSuffix(name, filepath.Ext(name))) {
		return "fr"
	}
	return ""
}

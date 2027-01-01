package metadata

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// chapterPages is the fewest pages that make a chapter of page names. Fewer are a
	// spread or the scanner's own page, which belong to what is before them.
	chapterPages = 4
	// restartsAt is the highest number a chapter's first page has.
	restartsAt = 3
)

var (
	pageBracketRe = regexp.MustCompile(`\([^()]*\)|\[[^\[\]]*\]|\{[^{}]*\}`)
	lastNumberRe  = regexp.MustCompile(`^(.*\D)?(\d+)\D*$`)
	pageWordRe    = regexp.MustCompile(`(?i)(?:^|[\s_.\-#]|\b)(?:pages?|pg|p)$`)
	// chapterEndRe is a chapter's number at the end of what is before the page's:
	// "One Piece v01 c001".
	chapterEndRe = regexp.MustCompile(`(?i)(?:^|[\s_.\-]|\d)(?:c|ch|chap|chapter|chapitre|kapitel)[\s_.\-]*(\d+(?:\.\d+)?)$`)
)

// pagePlace is what a page's file name says: what comes before its number, and that.
func pagePlace(name string) (before string, number int, ok bool) {
	base := path.Base(strings.ReplaceAll(name, `\`, "/"))
	base = strings.TrimSuffix(base, path.Ext(base))
	m := lastNumberRe.FindStringSubmatch(strings.TrimSpace(pageBracketRe.ReplaceAllString(base, " ")))
	if m == nil {
		return "", 0, false
	}
	number, err := strconv.Atoi(m[2])
	const around = " _-–—.,#"
	before = strings.TrimRight(m[1], around)
	before = strings.TrimRight(pageWordRe.ReplaceAllString(before, ""), around)
	before = strings.Join(strings.Fields(strings.ReplaceAll(before, "_", " ")), " ")
	return before, number, err == nil
}

// PageNameChapters are the chapters that the names of the pages make in a book put
// together from several comics: "Saga 001-01.jpg" and on, and then "Saga 002-01.jpg".
// pageNames are in reading order. Nil unless every part has a number of its own, and its
// pages are counted from the start again or it is called a chapter.
func PageNameChapters(pageNames []string) []Chapter {
	type part struct {
		name         string
		start, pages int
		first        int // the number of its first page
	}
	var parts []part
	for i, n := range pageNames {
		before, number, ok := pagePlace(n)
		if last := len(parts) - 1; ok && last >= 0 && strings.EqualFold(parts[last].name, before) {
			parts[last].pages++
			continue
		}
		if !ok {
			before = ""
		}
		parts = append(parts, part{name: before, start: i, pages: 1, first: number})
	}
	var kept []part
	for _, p := range parts {
		switch last := len(kept) - 1; {
		case last >= 0 && strings.EqualFold(kept[last].name, p.name): // after a spread
			kept[last].pages += p.pages
		case p.pages >= chapterPages:
			kept = append(kept, p)
		}
	}
	if len(kept) < 2 {
		return nil
	}
	seen := map[string]bool{}
	var out []Chapter
	for _, p := range kept {
		key := strings.ToLower(p.name)
		chapter := chapterEndRe.FindStringSubmatch(p.name)
		if seen[key] || !strings.ContainsAny(p.name, "0123456789") || !utf8.ValidString(p.name) || chapter == nil && p.first > restartsAt {
			return nil
		}
		seen[key] = true
		title := strings.TrimSpace(truncRunes(p.name, 80))
		if chapter != nil {
			title = "Chapter " + plainNumber(chapter[1])
		} else if strings.Trim(p.name, "0123456789") == "" {
			title = "Chapter " + plainNumber(p.name)
		}
		out = append(out, Chapter{Page: p.start, Title: title})
	}
	return out
}

// plainNumber is "3" for "003".
func plainNumber(s string) string {
	s = strings.TrimLeft(s, "0")
	if s == "" || s[0] == '.' {
		s = "0" + s
	}
	return s
}

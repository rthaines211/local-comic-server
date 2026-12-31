package metadata

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// OutlineItem is one line of a table of contents: a PDF's bookmarks, or an
// ePUB's own contents. The lines under it come right after it, one deeper.
type OutlineItem struct {
	Title string
	Page  int // -1 when it leads nowhere
	Depth int // 0 for the top
}

// OutlineChapters are the chapters a table of contents makes in a comic of
// pages pages. A comic of one chapter has none to choose from, and a line for
// almost every page (what some programs write) is no table of contents. When
// only the deepest lines make it so, the lines above them count.
func OutlineChapters(items []OutlineItem, pages int) []Chapter {
	deepest := 0
	for _, it := range items {
		deepest = max(deepest, it.Depth)
	}
	for depth := deepest; depth >= 0; depth-- {
		if c := outlineChapters(items, pages, depth); len(c) >= 2 && len(c)*2 <= pages {
			return c
		}
	}
	return nil
}

func outlineChapters(items []OutlineItem, pages, depth int) []Chapter {
	type line struct {
		Chapter
		above string // the titles of the lines it is under
	}
	var lines []line
	var over []string // the titles above, by depth
	titles := map[string]int{}
	for _, it := range items {
		if it.Depth > depth || it.Depth < 0 {
			continue
		}
		title := outlineTitle(it.Title)
		for len(over) < it.Depth {
			over = append(over, "")
		}
		over = over[:it.Depth]
		above := strings.Join(slices.DeleteFunc(slices.Clone(over), func(s string) bool { return s == "" }), " - ")
		over = append(over, title)
		if it.Page < 0 || it.Page >= pages {
			continue
		}
		titles[title]++
		lines = append(lines, line{Chapter{Page: it.Page, Title: title}, above})
	}
	slices.SortStableFunc(lines, func(a, b line) int { return a.Page - b.Page })
	var out []Chapter
	for i, l := range lines {
		// "Volume 1" and its "Chapter 1" start on the same page: the deeper line
		// is the chapter. Of two beside each other the first is.
		if i+1 < len(lines) && lines[i+1].Page == l.Page && lines[i+1].above == strings.TrimPrefix(l.above+" - "+l.Title, " - ") {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Page == l.Page {
			continue
		}
		if titles[l.Title] > 1 && l.above != "" { // each volume has a "Chapter 1"
			l.Title = l.above + " - " + l.Title
		}
		if l.Title = strings.Trim(truncRunes(l.Title, 80), " -"); l.Title == "" {
			l.Title = "Chapter " + strconv.Itoa(len(out)+1)
		}
		out = append(out, l.Chapter)
	}
	return out
}

// Programs that join files make a bookmark of each file's name.
var outlineExt = regexp.MustCompile(`(?i)\.(pdf|cbz|cbr|jpe?g|png|webp|tiff?|x?html?)$`)

func outlineTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar || r == '\ufeff' {
			return ' '
		}
		return r
	}, s)
	return outlineExt.ReplaceAllString(strings.Join(strings.Fields(s), " "), "")
}

// metadata/chapters_detect.go
package metadata

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Candidate struct {
	Page       int    `json:"page"`
	Title      string `json:"title"`
	Source     string `json:"source"`     // comicinfo|contents|folder|filename|ocr
	Confidence string `json:"confidence"` // high|medium|low
}

var (
	imgExt      = regexp.MustCompile(`(?i)\.(jpg|jpeg|png|gif|webp)$`)
	titledName  = regexp.MustCompile(`^[Pp]?0*\d+\s*[-_]\s*\S`)
	titlePrefix = regexp.MustCompile(`^[Pp]?0*\d+\s*[-_]\s*`)
	junkTitle   = regexp.MustCompile(`^(?i)z\.?\s`)
)

// truncRunes caps s to at most n runes without splitting a multibyte rune.
func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// CleanChapterTitle strips a page-number prefix and extension, normalizes
// separators/whitespace, trims a dangling "(" and stray punctuation, caps at
// 80 chars, and returns "" for junk (caller substitutes "Chapter N").
func CleanChapterTitle(raw string) string {
	s := path.Base(raw)
	s = imgExt.ReplaceAllString(s, "")
	s = titlePrefix.ReplaceAllString(s, "")
	if junkTitle.MatchString(s) {
		return ""
	}
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimRight(s, " (-–—:·")
	s = strings.TrimSpace(s)
	if len([]rune(s)) > 80 {
		s = strings.TrimSpace(truncRunes(s, 80))
	}
	return s
}

// HarvestStructural derives chapter candidates from folder layout and titled
// filenames over the sorted page-name list. Folder signal takes precedence
// over filenames, and parts of the book in those over titles. Each requires >=2 groups to emit. Returns nil if neither
// applies.
func HarvestStructural(pageNames []string) []Candidate {
	if c := folderCandidates(pageNames); len(c) >= 2 {
		return c
	}
	if chapters := PageNameChapters(pageNames); len(chapters) >= 2 {
		var out []Candidate
		for _, c := range chapters {
			out = append(out, Candidate{Page: c.Page, Title: c.Title, Source: "filename", Confidence: "high"})
		}
		return out
	}
	if c := filenameCandidates(pageNames); len(c) >= 2 {
		return c
	}
	return nil
}

func folderCandidates(pageNames []string) []Candidate {
	var out []Candidate
	for _, c := range FolderChapters(pageNames) {
		out = append(out, Candidate{Page: c.Page, Title: c.Title, Source: "folder", Confidence: "high"})
	}
	return out
}

// A folder with only the cover in it is no chapter.
var coverFolder = regexp.MustCompile(`(?i)^(?:(?:front|back)[ ._-]?)?covers?$`)

// FolderChapters are the chapters a comic's folders make: each starts at the
// first page of its folder and has the folder's name. pageNames are in reading
// order. Pages beside the chapter folders belong to none, or to the one before
// them. Nil when there are fewer than two such folders, or about as many as
// pages, which isn't a division into chapters.
func FolderChapters(pageNames []string) []Chapter {
	dirs := make([]string, len(pageNames))
	for i, n := range pageNames {
		dirs[i] = path.Dir(strings.ReplaceAll(n, `\`, "/")) // some Windows programs
	}
	top := commonFolder(dirs)
	seen := map[string]bool{top: true}
	var starts []int
	titles := map[string]int{}
	for i, dir := range dirs {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if coverFolder.MatchString(path.Base(dir)) {
			continue
		}
		starts = append(starts, i)
		titles[folderTitle(path.Base(dir))]++
	}
	if len(starts) < 2 || len(starts)*2 > len(pageNames) {
		return nil
	}
	var out []Chapter
	for n, i := range starts {
		title := folderTitle(path.Base(dirs[i]))
		if titles[title] > 1 { // "Volume 1/Chapter 1" and "Volume 2/Chapter 1"
			rest := strings.TrimPrefix(dirs[i], top+"/")
			title = folderTitle(strings.ReplaceAll(rest, "/", " - "))
		}
		if title == "" {
			title = "Chapter " + strconv.Itoa(n+1)
		}
		out = append(out, Chapter{Page: i, Title: title})
	}
	return out
}

// commonFolder is the deepest folder that all of dirs are in, or "." for none.
func commonFolder(dirs []string) string {
	if len(dirs) == 0 {
		return "."
	}
	top := dirs[0]
	for _, dir := range dirs {
		for top != "." && top != "/" && dir != top && !strings.HasPrefix(dir, top+"/") {
			top = path.Dir(top)
		}
	}
	return top
}

// folderTitle is a folder's name for showing, or "" when it can't be read (an
// old zip in another alphabet). Unlike a page's, its number stays: "01 - Exit".
func folderTitle(name string) string {
	if !utf8.ValidString(name) {
		return ""
	}
	name = strings.Join(strings.Fields(strings.ReplaceAll(name, "_", " ")), " ")
	return strings.TrimSpace(truncRunes(name, 80))
}

func filenameCandidates(pageNames []string) []Candidate {
	var out []Candidate
	for i, n := range pageNames {
		base := path.Base(n)
		if !titledName.MatchString(base) {
			continue
		}
		title := CleanChapterTitle(base)
		if title == "" {
			title = "Chapter"
		}
		out = append(out, Candidate{Page: i, Title: title, Source: "filename", Confidence: "high"})
	}
	return out
}

package metadata

import (
	"regexp"
	"strconv"
)

// Tagging apps leave ComicVine's own number of a comic in its details:
//
//	Notes: Tagged with ComicTagger 1.5.5 using info from Comic Vine on 2022-04-16 15:52:26.  [Issue ID 140529]
//	Notes: Scraped metadata from ComicVine [CVDB140529].
//	Web:   https://comicvine.gamespot.com/saga-1/4000-140529/
//
// ComicTagger writes "[Issue ID 1]" for Metron and others too, whose numbers
// mean something else, so ComicVine has to be named before it.
var (
	vineNotes = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bCVDB(\d+)\b`),
		regexp.MustCompile(`(?i)\bcomic ?vine\b[^\[\]\r\n]*\[Issue ID:? ?(\d+)\]`),
	}
	vineIssueWeb  = regexp.MustCompile(`(?i)\bcomicvine\.(?:gamespot\.)?com/[^\s,;]*\b4000-(\d+)`)
	vineVolumeWeb = regexp.MustCompile(`(?i)\bcomicvine\.(?:gamespot\.)?com/[^\s,;]*\b4050-(\d+)`)
)

// vineNumbers returns ComicVine's numbers of the issue and the volume that a
// comic's details give, 0 for none. Details that give two different ones say
// nothing.
func vineNumbers(notes, web string) (issue, volume int) {
	issues := map[int]bool{}
	for _, re := range vineNotes {
		gather(issues, re, notes)
	}
	gather(issues, vineIssueWeb, web)
	volumes := map[int]bool{}
	gather(volumes, vineVolumeWeb, web)
	return only(issues), only(volumes)
}

func gather(into map[int]bool, re *regexp.Regexp, text string) {
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			into[n] = true
		}
	}
}

func only(set map[int]bool) int {
	if len(set) == 1 {
		for n := range set {
			return n
		}
	}
	return 0
}

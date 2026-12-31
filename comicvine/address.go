package comicvine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ComicVine's own number of a thing has its kind in front: 4050 is a volume and
// 4000 an issue. Its pages are at ".../saga/4050-46568/".
var addressRe = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.)?comicvine\.(?:gamespot\.)?com/(?:[^\s/?#]+/)?(4050|4000)-(\d{1,9})(?:[/?#]\S*)?$|^(4050|4000)-(\d{1,9})/?$`)

// ParseAddress is which volume or issue a page of ComicVine is about, 0 for the
// other. ok is false when s isn't the address of either.
func ParseAddress(s string) (volume, issue int, ok bool) {
	m := addressRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, 0, false
	}
	n, err := strconv.Atoi(m[2] + m[4])
	if err != nil || n == 0 {
		return 0, 0, false
	}
	if m[1]+m[3] == "4050" {
		return n, 0, true
	}
	return 0, n, true
}

// IssueURL is the page about an issue.
func IssueURL(id int) string {
	if id <= 0 {
		return ""
	}
	return fmt.Sprintf("https://comicvine.gamespot.com/issue/4000-%d/", id)
}

// VolumeURL is the page about a volume. ComicVine looks only at the number.
func VolumeURL(id int) string {
	if id <= 0 {
		return ""
	}
	return fmt.Sprintf("https://comicvine.gamespot.com/volume/4050-%d/", id)
}

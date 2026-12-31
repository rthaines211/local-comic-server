package parse

import (
	"regexp"
	"strings"
)

// A "+" joins two names only before a letter: "Crossed +100" has a number of its
// own, and "+" at an end is part of the name.
var plusRe = regexp.MustCompile(`([\p{L}\p{N}.!?'’)])\s*\+\s*(\p{L})`)

// Joined is a title with "&" and "+" written out as "and", which people write all
// three ways: "Batman & Robin", "Batman + Robin", "Batman and Robin".
func Joined(title string) string {
	if strings.Contains(title, "&") {
		title = strings.Join(strings.Fields(strings.ReplaceAll(title, "&", " and ")), " ")
	}
	for strings.Contains(title, "+") {
		next := plusRe.ReplaceAllString(title, "$1 and $2")
		if next == title {
			break
		}
		title = next // "A+B+C": one match took the B
	}
	return title
}

var andRe = regexp.MustCompile(`(?i)\s+and\s+`)

// OtherJoiner is a title with its joiners written the other way, "" when it has
// none: to ask for one that wasn't found.
func OtherJoiner(title string) string {
	if joined := Joined(title); joined != title {
		return joined
	}
	if other := andRe.ReplaceAllString(title, " & "); other != title {
		return other
	}
	return ""
}

// JoinedKey is CanonicalKey with the joiners written out. It is a second key, not
// CanonicalKey itself: a title that has only one spelling keeps that one.
func JoinedKey(title string) string { return CanonicalKey(Joined(title)) }

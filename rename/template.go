// Package rename resolves filename templates from metadata fields.
package rename

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var placeholderRe = regexp.MustCompile(`\{([a-z_]+)(?::0(\d+))?\}`)

// Resolve substitutes {key} and {key:0N} placeholders from fields.
// A missing or empty field removes the placeholder together with the
// literal characters immediately preceding it (the segment's "lead"),
// so "{series} ({year})" without a year yields "Series" rather than
// "Series ()". Orphaned closing brackets left in the static tail by a
// collapsed segment are also removed, and whitespace is normalised.
func Resolve(tpl string, fields map[string]string) string {
	type segment struct {
		lead string // literal text before this placeholder
		key  string
		pad  int
	}

	var segs []segment
	last := 0
	for _, m := range placeholderRe.FindAllStringSubmatchIndex(tpl, -1) {
		seg := segment{
			lead: tpl[last:m[0]],
			key:  tpl[m[2]:m[3]],
		}
		if m[4] >= 0 {
			seg.pad, _ = strconv.Atoi(tpl[m[4]:m[5]])
		}
		segs = append(segs, seg)
		last = m[1]
	}
	tail := tpl[last:]

	// Track which opening brackets we actually emitted so we can detect
	// whether closing brackets in the tail are orphaned.
	openCount := 0 // net unmatched '(' emitted so far
	squareCount := 0

	var b strings.Builder
	for _, seg := range segs {
		val := fields[seg.key]
		if val == "" {
			// Collapsed: drop this segment's lead entirely.
			// Any opening brackets in the lead that we would have emitted
			// are not emitted, so no adjustment needed.
			continue
		}
		// Apply zero-padding if requested and value is a plain integer.
		if seg.pad > 0 {
			if n, err := strconv.Atoi(val); err == nil {
				val = fmt.Sprintf("%0*d", seg.pad, n)
			}
		}
		// Count bracket balance for the lead we're about to emit.
		for _, ch := range seg.lead {
			switch ch {
			case '(':
				openCount++
			case ')':
				if openCount > 0 {
					openCount--
				}
			case '[':
				squareCount++
			case ']':
				if squareCount > 0 {
					squareCount--
				}
			}
		}
		b.WriteString(seg.lead)
		b.WriteString(val)
	}

	// Append the static tail, skipping orphaned closing brackets
	// (those that have no matching open bracket in what we emitted).
	var tailBuilder strings.Builder
	for _, ch := range tail {
		switch ch {
		case ')':
			if openCount > 0 {
				openCount--
				tailBuilder.WriteRune(ch)
			}
			// else: orphaned closing paren — drop it
		case ']':
			if squareCount > 0 {
				squareCount--
				tailBuilder.WriteRune(ch)
			}
			// else: orphaned closing bracket — drop it
		default:
			tailBuilder.WriteRune(ch)
		}
	}

	out := b.String() + tailBuilder.String()

	// Normalise whitespace and trim stray leading/trailing punctuation.
	out = strings.Join(strings.Fields(out), " ")
	out = strings.TrimRight(out, "-# ")
	out = strings.TrimSpace(out)
	return out
}

// DotRefusal is the user-facing reason a name is refused. A scan passes over
// such files and folders, so the comic or series would leave the library.
const DotRefusal = "The name can't start with a dot. Files and folders that do are hidden, and LCS doesn't list them."

// maxNameBytes leaves room for an ending: disks take 255 bytes, or fewer
// letters than that.
const maxNameBytes = 200

// badSigns are the signs a Windows disk and most network drives can't store in
// a name. A Mac's own disk can, but the comic is stuck there then.
const badSigns = `<>:"/\|?*`

// replacer writes a name without them the way people do: "Batman: Year One" is
// "Batman - Year One", "What If...?" is "What If...".
var replacer = strings.NewReplacer(
	": ", " - ", ":", "-",
	"/", "-", "\\", "-", "|", "-",
	`"`, "'",
	"?", "", "*", "", "<", "", ">", "",
)

// reserved are names Windows keeps for itself, with any ending.
var reserved = regexp.MustCompile(`(?i)^(?:con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\s*\..*)?$`)

// SanitizeFilename makes a template result safe as the name of a file, without
// its ending, on any disk. Signs that can't be in one are replaced.
func SanitizeFilename(name string) (string, error) {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name)
	had := strings.ContainsAny(name, badSigns)
	// Path separators become dashes, not nothing: team-up volumes are named
	// "Batman/Green Arrow/The Question" upstream, and deleting the slashes
	// produces the unreadable "BatmanGreen ArrowThe Question".
	name = replacer.Replace(name)
	name = strings.TrimSpace(name)
	if had { // what was between two of them can be gone
		name = strings.Join(strings.Fields(name), " ")
		name = strings.TrimSpace(strings.TrimRight(name, "- "))
	}
	if name == "" {
		return "", fmt.Errorf("empty filename after sanitization")
	}
	if strings.HasPrefix(name, ".") {
		return "", errors.New(DotRefusal)
	}
	if reserved.MatchString(name) {
		name = "_" + name
	}
	if len(name) > maxNameBytes {
		cut := maxNameBytes
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = strings.TrimSpace(name[:cut])
	}
	return name, nil
}

// SanitizeFolder is SanitizeFilename for a folder, which has no ending: network
// drives drop dots at the end of a name.
func SanitizeFolder(name string) (string, error) {
	name, err := SanitizeFilename(name)
	if err != nil {
		return "", err
	}
	if name = strings.TrimRight(name, ". "); name == "" {
		return "", fmt.Errorf("empty folder name after sanitization")
	}
	return name, nil
}

var comicEnding = regexp.MustCompile(`(?i)\s*\.(?:cbz|cbr|cb7|cbt|zip|rar|pdf|epub)$`)

// TypedFile is the file name, with ending ext, for a name someone typed. An
// ending they typed too isn't part of the name, and doesn't change the file's
// own: that says what it is. The error is for the person: a name of theirs isn't
// changed behind their back.
func TypedFile(name, ext string) (string, error) {
	name = strings.TrimSpace(name)
	for comicEnding.MatchString(name) {
		name = comicEnding.ReplaceAllString(name, "")
	}
	if err := checkTyped(name); err != nil {
		return "", err
	}
	return name + ext, nil
}

// TypedFolder is TypedFile for a folder.
func TypedFolder(name string) (string, error) {
	name = strings.TrimSpace(name)
	if err := checkTyped(name); err != nil {
		return "", err
	}
	if strings.HasSuffix(name, ".") {
		return "", errors.New("A folder's name can't end with a dot: network drives and Windows drop it. Leave it out.")
	}
	return name, nil
}

func checkTyped(name string) error {
	switch {
	case name == "":
		return errors.New("name is required")
	case strings.HasPrefix(name, "."):
		return errors.New(DotRefusal)
	case len(name) > 240:
		return errors.New("That name is too long. Try a shorter one.")
	case strings.ContainsFunc(name, unicode.IsControl):
		return errors.New("The name has a line break or another hidden sign in it. Type it again.")
	case reserved.MatchString(name):
		return errors.New("Windows keeps that name for itself, so network drives can't store it. Try another one.")
	}
	var found []string
	for _, r := range badSigns {
		if strings.ContainsRune(name, r) {
			found = append(found, string(r))
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("The name can't have %s in it: network drives and Windows can't store that. Leave it out.", strings.Join(found, " or "))
	}
	return nil
}

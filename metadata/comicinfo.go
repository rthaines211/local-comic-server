package metadata

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Chapter struct {
	Page  int    `json:"page"`
	Title string `json:"title"`
}

// Arc is a story a comic is part of. Number is its place in it, "" when unknown.
type Arc struct {
	Name   string `json:"name"`
	Number string `json:"number,omitempty"`
}

type ComicInfo struct {
	Title       string    `xml:"Title" json:"title"`
	Series      string    `xml:"Series" json:"series"`
	Number      string    `xml:"Number" json:"number"`
	Format      string    `xml:"Format,omitempty"`
	Volume      string    `xml:"Volume,omitempty"`
	Writer      string    `xml:"Writer" json:"writer"`
	Penciller   string    `xml:"Penciller" json:"penciller"`
	Inker       string    `xml:"Inker,omitempty" json:"inker,omitempty"`
	Colorist    string    `xml:"Colorist,omitempty" json:"colorist,omitempty"`
	Letterer    string    `xml:"Letterer,omitempty" json:"letterer,omitempty"`
	CoverArtist string    `xml:"CoverArtist,omitempty" json:"cover_artist,omitempty"`
	Editor      string    `xml:"Editor,omitempty" json:"editor,omitempty"`
	Publisher   string    `xml:"Publisher" json:"publisher"`
	Genre       string    `xml:"Genre" json:"genre"`
	Characters  string    `xml:"Characters,omitempty" json:"characters,omitempty"`
	Teams       string    `xml:"Teams,omitempty" json:"teams,omitempty"`
	Year        int       `xml:"-" json:"year"`
	Month       int       `xml:"-" json:"month,omitempty"`
	Day         int       `xml:"-" json:"day,omitempty"`
	Summary     string    `xml:"Summary" json:"summary"`
	PageCount   int       `xml:"-" json:"page_count"`
	Chapters    []Chapter `xml:"-" json:"chapters,omitempty"`

	// ReadingDirection is "rtl" when the comic itself says so: an ePUB, or
	// RightToLeft below.
	ReadingDirection string `xml:"-" json:"reading_direction,omitempty"`

	// Incomplete says that the comic's file was cut off, so that pages are missing,
	// and DamagedPages lists the pages that can't be shown, or not without a flaw.
	Incomplete   bool  `xml:"-" json:"incomplete,omitempty"`
	DamagedPages []int `xml:"-" json:"damaged_pages,omitempty"`

	// RightToLeft is what a manga's details say (Manga is YesAndRightToLeft).
	// It isn't sent: SpinRack asks for ReadingDirection.
	RightToLeft bool `xml:"-" json:"-"`

	// VineIssue and VineVolume are ComicVine's numbers, when a tagging app left
	// them (vineNumbers).
	VineIssue  int `xml:"-" json:"-"`
	VineVolume int `xml:"-" json:"-"`

	// Arcs are the stories the comic is part of.
	Arcs []Arc `xml:"-" json:"-"`

	// FrontCover is the page that is marked as the front cover, when that isn't
	// the first one: taggers mark that one without anyone asking.
	FrontCover int `xml:"-" json:"-"`
}

// ParseComicInfo reads a ComicInfo.xml for showing. It takes what it can: a
// field that makes no sense (a year of "2016?") is left out and the rest used.
// An error means that nothing could be read. For writing, UpdateComicInfo is
// stricter. A MetronInfo.xml is understood as well.
func ParseComicInfo(data []byte) (*ComicInfo, error) {
	text, _, err := toUTF8(data)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(text)) == 0 {
		return &ComicInfo{}, nil
	}
	if isMetronInfo(text) {
		return parseMetronInfo(dropBadChars(text))
	}
	// Numbers are read as text: one bad one would end the whole read.
	var doc struct {
		ComicInfo
		Year      string `xml:"Year"`
		Month     string `xml:"Month"`
		Day       string `xml:"Day"`
		PageCount string `xml:"PageCount"`
		Manga     string `xml:"Manga"`
		Notes     string `xml:"Notes"`
		Web       string `xml:"Web"`
		Arc       string `xml:"StoryArc"`
		ArcNumber string `xml:"StoryArcNumber"`
		Pages     []struct {
			Image    string `xml:"Image,attr"`
			Bookmark string `xml:"Bookmark,attr"`
			Type     string `xml:"Type,attr"`
		} `xml:"Pages>Page"`
	}
	d := xml.NewDecoder(bytes.NewReader(dropBadChars(text)))
	d.CharsetReader = alreadyUTF8
	d.Strict = false // "Tom & Jerry"
	d.Entity = xml.HTMLEntity
	if err := d.Decode(&doc); err != nil {
		return nil, err
	}
	info := doc.ComicInfo
	info.Year, info.Month, info.Day = number(doc.Year), number(doc.Month), number(doc.Day)
	info.PageCount = number(doc.PageCount)
	info.RightToLeft = strings.EqualFold(strings.TrimSpace(doc.Manga), "YesAndRightToLeft")
	info.VineIssue, info.VineVolume = vineNumbers(doc.Notes, doc.Web)
	info.Arcs = storyArcs(doc.Arc, doc.ArcNumber)
	covers := false
	for _, p := range doc.Pages {
		page, err := strconv.Atoi(strings.TrimSpace(p.Image))
		if err != nil && p.Image != "" || page < 0 {
			continue
		}
		// Of more than one the first is.
		if !covers && slices.ContainsFunc(strings.Fields(p.Type), func(t string) bool { return strings.EqualFold(t, "FrontCover") }) {
			covers = true
			info.FrontCover = page
		}
		if p.Bookmark == "" {
			continue
		}
		info.Chapters = append(info.Chapters, Chapter{Page: page, Title: p.Bookmark})
	}
	return &info, nil
}

// storyArcs splits "Knightfall, Knightquest" with "3, 1". A comma can also be in
// the name: one number is of one story.
func storyArcs(names, numbers string) (out []Arc) {
	split := func(s string) (out []string) {
		for _, p := range strings.Split(s, ",") {
			out = append(out, strings.TrimSpace(p))
		}
		return out
	}
	arcs, places := split(names), split(numbers)
	if len(places) == 1 && places[0] != "" {
		arcs = []string{strings.TrimSpace(names)}
	}
	for i, name := range arcs {
		if name == "" {
			continue
		}
		a := Arc{Name: name}
		if len(places) == len(arcs) {
			a.Number = places[i]
		}
		out = append(out, a)
	}
	return out
}

// number is 0 for what isn't one, and for the -1 that taggers write for unknown.
func number(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

var charRef = regexp.MustCompile(`&#(?:x[0-9a-fA-F]+|[0-9]+);`)

// dropBadChars takes out the control characters that XML doesn't allow, bare or
// written as "&#x1F;" (as .NET taggers do), which end a parse.
func dropBadChars(text []byte) []byte {
	bad := func(r rune) bool {
		return r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xFFFE || r == 0xFFFF
	}
	text = bytes.Map(func(r rune) rune {
		if bad(r) {
			return -1
		}
		return r
	}, text)
	return charRef.ReplaceAllFunc(text, func(ref []byte) []byte {
		digits, base := string(ref[2:len(ref)-1]), 10
		if digits[0] == 'x' {
			digits, base = digits[1:], 16
		}
		n, err := strconv.ParseUint(digits, base, 32)
		if err != nil || n > 0x10FFFF || n >= 0xD800 && n < 0xE000 || bad(rune(n)) {
			return nil
		}
		return ref
	})
}

func alreadyUTF8(_ string, r io.Reader) (io.Reader, error) { return r, nil }

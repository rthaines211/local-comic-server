package enrichment

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// A series' folder also holds comics that aren't issues of it: annuals,
// specials, collected editions. ComicVine has those in volumes of their own.

type kind int

const (
	single kind = iota
	annual
	special
	oneShot
	book       // a collected edition
	unnumbered // a comic without a number, such as one in a Specials folder
)

var (
	specialRe = regexp.MustCompile(`(?i)\bspecials?\b|` + parse.Giant.String())
	oneShotRe = regexp.MustCompile(`(?i)\bone[- ]?shot\b`)
	volumeRe  = regexp.MustCompile(`(?i)\b(?:v|vol\.?|volume)\s*(\d+)\b`)

	// Signs of an edition in another language, in the brackets of a name or as
	// the French number their books: "Saga T01".
	bracketRe  = regexp.MustCompile(`\(([^)]*)\)|\[([^\]]*)\]`)
	languageRe = regexp.MustCompile(`(?i)^(?:fr|fra|vf|ger|deu|de|ita?|esp?|spa|por|pt|pt-br|nl|pol)$|` +
		`\b(?:french|fran[cç]aise?|german|deutsch|italiano?|spanish|espa[nñ]ol|castellano|portugu[eê]se?|dutch|polish)(?:\P{L}|$)`)
	tomeRe = regexp.MustCompile(`(?i)(?:^|\s)(?:T\d\d|tome\s*\d+)(?:\s|$)`)
)

func foreignName(name string) bool {
	for _, m := range bracketRe.FindAllStringSubmatch(name, -1) {
		if in := strings.TrimSpace(m[1] + m[2]); languageRe.MatchString(in) || metadata.ReprintPublisher(in) {
			return true
		}
	}
	return tomeRe.MatchString(strings.TrimSuffix(name, filepath.Ext(name)))
}

// kinds is what each comic of a series is.
type kinds struct {
	of    map[string]kind
	count map[kind]int
}

// kindsOf tells the comics of a series apart. A special in a series that is
// called one is an ordinary issue of it.
func kindsOf(s *store.Series, issues []store.Issue) kinds {
	title := titleFor(s, issues)
	k := kinds{of: make(map[string]kind, len(issues)), count: map[kind]int{}}
	for _, i := range issues {
		// With the folder's name to go by, so that the title of issue 12,
		// "Special Delivery", isn't taken for the name of the series.
		f := parse.ParseFileIn(i.Filename, title)
		format := i.Format
		if format == "" {
			format = f.Format
		}
		is := single
		switch {
		case format == "annual":
			is = annual
		case format == "tpb" || format == "hc" || format == "omnibus" || i.Format == "" && (f.IsCollection || store.BookFormat(s.FolderPath) != ""):
			is = book
		case i.Number == "":
			is = unnumbered
		case i.Format == "single":
		case i.Format == "one-shot" || oneShotRe.MatchString(f.Series) && !oneShotRe.MatchString(s.Name):
			is = oneShot
		case specialRe.MatchString(f.Series) && !specialRe.MatchString(s.Name):
			is = special
		}
		k.of[i.ID] = is
		k.count[is]++
	}
	return k
}

func titleFor(s *store.Series, issues []store.Issue) string {
	names := make([]string, len(issues))
	for i, iss := range issues {
		names[i] = iss.Filename
	}
	return parse.SeriesTitle(store.SeriesFolderName(s), names)
}

// own is whether a comic counts as an issue of the series: the ordinary ones
// do, and when there are none, all do.
func (k kinds) own(id string) bool { return k.count[single] == 0 || k.of[id] == single }

// inVolume is whether a comic can be the issue of that number in a volume.
// Annual 1 isn't issue 1, even when it's the only comic in the folder.
func (k kinds) inVolume(id, volumeName string) bool {
	switch k.of[id] {
	case annual:
		return strings.Contains(strings.ToLower(volumeName), "annual")
	case special:
		return specialRe.MatchString(volumeName)
	case single:
		return true
	}
	return k.count[k.of[id]] == len(k.of)
}

// contents is what the comics of a series say about it.
type contents struct {
	extra     int  // how many aren't issues of their own: annuals and the like, second copies
	collected bool // all of them are collected editions
	foreign   bool
}

func lookThrough(s *store.Series, issues []store.Issue) contents {
	k := kindsOf(s, issues)
	title := titleFor(s, issues)
	c := contents{collected: len(issues) > 0 && k.count[book] == len(issues)}
	foreign := 0
	have := map[string][]copyOf{}
	for _, i := range issues {
		if foreignName(i.Filename) {
			foreign++
		}
		if !k.own(i.ID) {
			c.extra++
			continue
		}
		number := parse.WithoutVariant(NormalizeIssueNumber(i.Number))
		if number == "" {
			continue
		}
		this := copyFrom(i.Filename, title)
		second := false
		for n, other := range have[number] {
			if merged, ok := this.same(other); ok {
				have[number][n], second = merged, true
				break
			}
		}
		if second {
			c.extra++
		} else {
			have[number] = append(have[number], this)
		}
	}
	c.foreign = foreignName(filepath.Base(s.FolderPath)) || len(issues) > 0 && foreign*2 >= len(issues)
	return c
}

// copyOf is what a file name says besides the number. Two files of one number
// are copies of one issue only if nothing in their names says otherwise: the
// folder can hold two series of one name.
type copyOf struct{ name, volume, year string }

func copyFrom(filename, title string) copyOf {
	f := parse.ParseFileIn(filename, title)
	c := copyOf{name: NormalizeName(f.Series)}
	if m := volumeRe.FindStringSubmatch(filename); m != nil {
		c.volume = strings.TrimLeft(m[1], "0")
	}
	if m := yearRe.FindStringSubmatch(filename); m != nil {
		c.year = m[1]
	}
	return c
}

// same is whether a and b can be copies, and what's then known of both.
func (a copyOf) same(b copyOf) (copyOf, bool) {
	ok := true
	pick := func(x, y string) string {
		if x == "" {
			return y
		}
		ok = ok && (y == "" || x == y)
		return x
	}
	return copyOf{pick(a.name, b.name), pick(a.volume, b.volume), pick(a.year, b.year)}, ok
}

// fixExtras takes the details of issue 1 off Annual 1, which older versions
// gave them to.
func (w *Worker) fixExtras() error {
	alike, err := w.Store.ListIssuesMatchedAlike()
	if err != nil {
		return err
	}
	bySeries := map[string][]string{}
	for _, i := range alike {
		bySeries[i.SeriesID] = append(bySeries[i.SeriesID], i.ID)
	}
	for id, ids := range bySeries {
		s, err := w.Store.GetSeries(id)
		if err != nil {
			return err
		}
		issues, err := w.Store.ListIssues(id)
		if err != nil {
			return err
		}
		k := kindsOf(s, issues)
		if k.count[single] == 0 {
			continue
		}
		fixed := false
		for _, issue := range ids {
			if k.of[issue] != annual && k.of[issue] != special {
				continue
			}
			if err := w.Store.ClearIssueMatchDetails(issue); err != nil {
				return err
			}
			fixed = true
		}
		if fixed {
			if err := w.Store.TouchSeries(id); err != nil {
				return err
			}
		}
	}
	return nil
}

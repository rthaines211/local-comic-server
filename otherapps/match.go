package otherapps

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/rthaines211/gutter-server/match/parse"
)

// Ours is a comic in LCS's library, as it is compared with theirs.
type Ours struct {
	ID        string
	Path      string // below the comics folder, with "/"
	Size      int64  // 0 when not known
	Pages     int    // 0 when not known
	Series    []string
	Number    string
	StartYear int // of the series, 0 when not known
	Year      int // of the comic, 0 when not known
	VineID    int // ComicVine's issue, 0 when not known
	Annual    bool
}

// Index finds a comic of LCS for one of another app.
type Index struct {
	all    []Ours
	byName map[string][]int // file name without its extension
	bySize map[int64][]int
	byVine map[int][]int
	byBook map[bookKey][]int
}

type bookKey struct{ series, number string }

// NewIndex makes an Index of ours.
func NewIndex(ours []Ours) *Index {
	x := &Index{all: ours, byName: map[string][]int{}, bySize: map[int64][]int{}, byVine: map[int][]int{}, byBook: map[bookKey][]int{}}
	for i, o := range ours {
		n := nameOf(o.Path)
		x.byName[n] = append(x.byName[n], i)
		if o.Size > 0 {
			x.bySize[o.Size] = append(x.bySize[o.Size], i)
		}
		if o.VineID > 0 {
			x.byVine[o.VineID] = append(x.byVine[o.VineID], i)
		}
		for _, s := range seriesKeys(o.Series...) {
			k := bookKey{s, parse.NormalizeNumber(o.Number)}
			x.byBook[k] = append(x.byBook[k], i)
		}
	}
	return x
}

func seriesKeys(names ...string) []string {
	var keys []string
	for _, n := range names {
		for _, k := range []string{parse.CanonicalKey(n), parse.JoinedKey(n)} {
			if k != "" && !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	return keys
}

// nameOf is a file's name to compare. A comic can have been made another format.
func nameOf(p string) string {
	b := path.Base(p)
	if e := path.Ext(b); len(e) <= 5 {
		b = strings.TrimSuffix(b, e)
	}
	return parse.Fold(strings.ToLower(b))
}

// foldersAlike counts the folders right above two files that have the same names,
// and says whether that is as far as either goes.
func foldersAlike(a, b string) (n int, all bool) {
	x, y := strings.Split(path.Dir(a), "/"), strings.Split(path.Dir(b), "/")
	for len(x) > 0 && len(y) > 0 {
		p, q := x[len(x)-1], y[len(y)-1]
		if p == "." || p == "" || q == "." || q == "" {
			break
		}
		if parse.Fold(strings.ToLower(p)) != parse.Fold(strings.ToLower(q)) {
			return n, false
		}
		n, x, y = n+1, x[:len(x)-1], y[:len(y)-1]
	}
	return n, true
}

// Found is what Find says.
type Found int

const (
	None    Found = iota
	One           // this one
	Unclear       // more than one fits
)

// Find gives the comic of LCS that c is. sameStart tells whether the comic id
// begins with the bytes that c.Hash is of; it reads the file, and is asked only
// where nothing else decides. A comic that merely could be the same isn't given.
func (x *Index) Find(c Comic, sameStart func(id string) bool) (Ours, Found) {
	// The same name in the same folder.
	named := x.byName[nameOf(c.Path)]
	best, most := []int(nil), 0
	for _, i := range named {
		n, all := foldersAlike(c.Path, x.all[i].Path)
		if n == 0 && !all {
			continue
		}
		if n == 0 && !x.same(c, i) { // one of the two lies in no folder
			continue
		}
		// "Annuals/001.cbz" is in more than one series.
		if n == 1 && !all && c.Pages > 0 && x.all[i].Pages > 0 && !x.same(c, i) {
			continue
		}
		switch {
		case best == nil || n > most:
			best, most = []int{i}, n
		case n == most:
			best = append(best, i)
		}
	}
	if o, f := x.pick(c, best); f != None {
		return o, f
	}
	// The same name in another folder, and it is as large.
	var also []int
	for _, i := range named {
		if x.same(c, i) {
			also = append(also, i)
		}
	}
	if o, f := x.pick(c, also); f != None {
		return o, f
	}
	// Another name, the same file.
	if c.Size > 0 {
		var same []int
		for _, i := range x.bySize[c.Size] {
			if c.Hash != "" {
				if sameStart(x.all[i].ID) {
					same = append(same, i)
				}
			} else if c.Pages > 0 && c.Pages == x.all[i].Pages && c.Number != "" && parse.NormalizeNumber(c.Number) == parse.NormalizeNumber(x.all[i].Number) {
				same = append(same, i)
			}
		}
		if len(same) > 0 {
			return x.pick(c, same)
		}
	}
	// The same issue with as many pages.
	var issue []int
	if c.VineID > 0 {
		issue = x.byVine[c.VineID]
	}
	if len(issue) == 0 && c.Number != "" {
		for _, s := range seriesKeys(c.Series) {
			for _, i := range x.byBook[bookKey{s, parse.NormalizeNumber(c.Number)}] {
				if !slices.Contains(issue, i) {
					issue = append(issue, i)
				}
			}
		}
	}
	issue = slices.DeleteFunc(slices.Clone(issue), func(i int) bool { return c.Pages <= 0 || x.all[i].Pages != c.Pages })
	return x.pick(c, issue)
}

// same reports whether a file of the same name is the same comic: as large, or with
// as many pages where a size isn't known or LCS or the other app wrote into it.
func (x *Index) same(c Comic, i int) bool {
	o := x.all[i]
	return c.Size > 0 && c.Size == o.Size || c.Pages > 0 && c.Pages == o.Pages
}

// pick chooses among comics that fit as well: the one that is as large, if that
// is one.
func (x *Index) pick(c Comic, fit []int) (Ours, Found) {
	if len(fit) > 1 && c.Size > 0 {
		if large := only(fit, func(i int) bool { return x.all[i].Size == c.Size }); len(large) == 1 {
			fit = large
		}
	}
	switch len(fit) {
	case 0:
		return Ours{}, None
	case 1:
		return x.all[fit[0]], One
	}
	return x.all[fit[0]], Unclear
}

func only(list []int, ok func(int) bool) (out []int) {
	for _, i := range list {
		if ok(i) {
			out = append(out, i)
		}
	}
	return out
}

// FindBook gives the comic of LCS that a book of a reading list means.
func (x *Index) FindBook(b Book) (Ours, Found) {
	if b.VineID > 0 {
		if fit := x.byVine[b.VineID]; len(fit) > 0 {
			return x.all[fit[0]], One // two of them are two copies of it
		}
	}
	number := parse.NormalizeNumber(b.Number)
	var fit []int
	if b.File != "" {
		for _, i := range x.byName[nameOf(b.File)] {
			if x.fits(b, i, false) && parse.NormalizeNumber(x.all[i].Number) == number {
				fit = append(fit, i)
			}
		}
	}
	if len(fit) != 1 {
		fit = nil
		for _, s := range seriesKeys(b.Series) {
			for _, i := range x.byBook[bookKey{s, number}] {
				if x.fits(b, i, true) && !slices.Contains(fit, i) {
					fit = append(fit, i)
				}
			}
		}
	}
	if len(fit) < 2 {
		return x.pick(Comic{}, fit)
	}
	// The one that agrees best, when no other agrees as well.
	score := func(i int) (n int) {
		o := x.all[i]
		if b.Volume > 0 && o.StartYear == b.Volume {
			n += 2
		}
		if b.Year > 0 && o.Year == b.Year {
			n++
		}
		return n
	}
	slices.SortStableFunc(fit, func(a, c int) int { return cmp.Compare(score(c), score(a)) })
	if score(fit[0]) > score(fit[1]) || path.Dir(x.all[fit[0]].Path) == path.Dir(x.all[fit[1]].Path) {
		return x.all[fit[0]], One
	}
	return x.all[fit[0]], Unclear
}

// fits reports whether nothing that both tell is different. A series called the
// same that began in another year is another series; a comic is dated a year off
// at most, as its cover is ahead of when it came out.
func (x *Index) fits(b Book, i int, annual bool) bool {
	o := x.all[i]
	far := func(a, b int) bool { return a > 1800 && b > 1800 && (a-b > 1 || b-a > 1) }
	if far(b.Volume, o.StartYear) || far(b.Year, o.Year) {
		return false
	}
	return !annual || (parse.IsAnnual(b.Series) || parse.IsAnnual(b.Format)) == o.Annual
}

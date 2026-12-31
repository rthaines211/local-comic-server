package archive

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// ImageEntryNames lists the archive's entries named like pictures, in archive
// order, without extracting them. The junk Macs add (isMacJunk) is among them:
// it counted as pages once, and the maps below need to know where it was.
func ImageEntryNames(path string) ([]string, error) {
	var all []string
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cbz":
		if !IsCBZ(path) {
			return nil, nil // didn't open when pages were numbered another way
		}
		zr, err := openZip(path)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		for _, f := range zr.File {
			all = append(all, f.Name)
		}
	case ".cbr":
		if err := orIncomplete(walkCBR(path, func(name string, _ func(io.Writer) error) error {
			all = append(all, name)
			return nil
		})); err != nil {
			return nil, err
		}
	case ".pdf", ".epub", ".cb7", ".cbt", ".zip", ".rar":
		return nil, nil // their order never came from names, or they didn't open then
	default:
		return nil, fmt.Errorf("unsupported format: %s", path)
	}
	var names []string
	for _, n := range all {
		if isImageName(n) {
			names = append(names, n)
		}
	}
	return names, nil
}

// PageNames lists the names a comic's pages have in its file, in the order they
// are shown. nil for a PDF or an ePUB, where the order isn't theirs.
func PageNames(path string) (_ []string, err error) {
	defer caught(path, &err)
	f := formatOf(path)
	switch {
	case f.unpacks(path) || isPack(path):
		var names []string
		err := walkCBR(path, func(name string, _ func(io.Writer) error) error {
			if isImageName(name) && !isMacJunk(name) {
				names = append(names, name)
			}
			return nil
		})
		if errors.Is(err, ErrIncomplete) || err == nil && len(names) == 0 {
			// The last page may be cut off, and isn't shown then. Or no page is
			// named like one.
			names = nil
			var n int
			if n, _, _, err = walkPages(path, func(name string, info bool, write func(io.Writer) error) error {
				if !info {
					names = append(names, name)
				}
				return write(io.Discard)
			}); err == nil {
				names = names[:n]
			}
		}
		sort.SliceStable(names, func(i, j int) bool { return PageLess(names[i], names[j]) })
		return names, err
	case f == isZip:
		r, err := OpenCBZ(path)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return r.PageNames(), nil
	}
	return nil, nil
}

// PageOrderMap returns m with m[old] = new: old is a page's index in the
// former byte-order sort, new its index now. Entries are tracked by position,
// so duplicate names still map one-to-one. A Mac's junk file that counted as a
// page has -1-new, where new is the page that follows it (the last page when
// none does). Nil when nothing moved.
func PageOrderMap(names []string) []int {
	return pageMap(names, firstKinds, func(a, b string) bool { return a < b })
}

// JunkPageMap is PageOrderMap from the later numbering: in natural order, but
// with a Mac's junk files counted as pages.
func JunkPageMap(names []string) []int { return pageMap(names, firstKinds, pageLessByName) }

// CoverPageMap is PageOrderMap from the numbering after that: without the junk,
// but with a page named cover where its name put it.
func CoverPageMap(names []string) []int {
	return pageMap(slices.DeleteFunc(slices.Clone(names), isMacJunk), firstKinds, pageLessByName)
}

// MorePagesMap is PageOrderMap from the numbering after that: today's, but
// without the pages of kinds LCS didn't know then.
func MorePagesMap(names []string) []int {
	return pageMap(slices.DeleteFunc(slices.Clone(names), isMacJunk), func(name string) bool {
		return firstKinds(name) || strings.EqualFold(filepath.Ext(name), ".avif")
	}, PageLess)
}

// firstKinds reports whether a page has one of the endings LCS always knew.
func firstKinds(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	}
	return false
}

// OldPageMap is CoverPageMap, with every kind of page, for the comic at path, of any format. It is for
// page numbers from outside, such as the bookmarks in a ComicInfo.xml, which
// were written by programs that go by the name.
func OldPageMap(path string) ([]int, error) {
	var names []string
	add := func(n string) {
		if isImageName(n) {
			names = append(names, n)
		}
	}
	switch formatOf(path) {
	case isPDF, isEPUB, unknown:
		return nil, nil
	case isZip:
		zr, err := openZip(path)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		for _, f := range zr.File {
			add(f.Name)
		}
	default:
		if err := orIncomplete(walkCBR(path, func(name string, _ func(io.Writer) error) error {
			add(name)
			return nil
		})); err != nil {
			return nil, err
		}
	}
	return pageMap(slices.DeleteFunc(names, isMacJunk), isImageName, pageLessByName), nil
}

// pageMap makes such a map. counted tells what was a page then.
func pageMap(names []string, counted func(name string) bool, oldLess func(a, b string) bool) []int {
	newPos := make([]int, len(names)) // entry index -> new page index
	pages := 0
	for _, e := range sortedIndices(names, PageLess) {
		if !isMacJunk(names[e]) {
			newPos[e] = pages
			pages++
		}
	}
	if pages == 0 {
		return nil
	}
	oldOrder := slices.DeleteFunc(sortedIndices(names, oldLess), func(e int) bool { return !counted(names[e]) })
	m := make([]int, len(oldOrder))
	same := true
	next := pages - 1 // the page after the one looked at, so go backwards
	for old := len(oldOrder) - 1; old >= 0; old-- {
		e := oldOrder[old]
		if isMacJunk(names[e]) {
			m[old] = -1 - next
		} else {
			next = newPos[e]
			m[old] = next
		}
		same = same && m[old] == old
	}
	if same {
		return nil
	}
	return m
}

func sortedIndices(names []string, less func(a, b string) bool) []int {
	idx := make([]int, len(names))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return less(names[idx[i]], names[idx[j]]) })
	return idx
}

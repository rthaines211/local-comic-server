package writeback

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"strings"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// A Change is one field that is written into a comic's ComicInfo.xml.
type Change struct {
	Field string `json:"field"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

// A Plan is what writing a comic's details would do to its file.
type Plan struct {
	Filename string `json:"filename"`
	// Changes is empty when the file says everything already. Then it isn't touched.
	Changes []Change `json:"changes"`
	// NewFilename is what the comic is called after, when it has to become a CBZ.
	NewFilename string `json:"new_filename,omitempty"`
	// Kept is why the file stays as it is, "" when it doesn't: LCS keeps the
	// details of such a comic itself.
	Kept string `json:"kept,omitempty"`

	src  *store.WritebackSource
	path string
	old  []byte // the ComicInfo.xml to start from
	set  *metadata.ComicInfo
}

// PlanFor reads a comic and what LCS knows of it, and changes nothing. The error
// says why the details can't be written.
func PlanFor(st *store.Store, comicID string) (*Plan, error) {
	src, err := st.WritebackSource(comicID)
	if err != nil {
		return nil, err
	}
	// The issue's own folder, from its series' folder_path. Probing every
	// root by folder name could hit a same-named folder in another root.
	p := &Plan{Filename: src.Filename, Changes: []Change{}, src: src, path: filepath.Join(src.Dir, src.Filename)}

	// PDFs and ePUBs have no ComicInfo.xml — DB-only metadata is the whole story
	// for them. An ePUB must not fall through: converting it deletes the book.
	if incloud.Only(p.path) {
		return nil, fmt.Errorf("this comic is only in %s. Download it in Finder first", incloud.Name(p.path))
	}
	if !archive.CanHoldDetails(p.path) {
		p.Kept = "A PDF or ePUB has no place for these details."
		return p, nil
	}
	isCBZ := archive.IsCBZ(p.path)
	named := strings.EqualFold(filepath.Ext(p.path), ".cbz")
	if !isCBZ && src.InTwinFolder && !named {
		// Converting renames the file; the downloader that owns a twin
		// folder would re-download it. DB-only, like a PDF.
		p.Kept = "Another app looks after this folder, and would download the comic again if it became a CBZ."
		return p, nil
	}

	// What the file says now. When it can't be read in full, nothing is
	// written, or it would be lost, and a CBR isn't converted for nothing.
	old, metron, err := archive.ReadBothDetails(p.path)
	if err != nil {
		return nil, fmt.Errorf("not written, the details in the comic can't be read: %w", err)
	}
	if old == nil && metron != nil {
		// The new ComicInfo.xml is what everyone reads from now on, so it starts
		// with what the other file says. That one stays in the comic.
		if old, err = metadata.MetronAsComicInfo(metron); err != nil {
			log.Printf("writeback %s: its MetronInfo.xml can't be read: %v", comicID, err)
			old = nil // nobody can, so nothing is lost
		}
	}
	was, err := metadata.ParseComicInfo(old)
	if err == nil {
		_, err = metadata.UpdateComicInfo(old, &metadata.ComicInfo{})
	}
	if err != nil {
		return nil, fmt.Errorf("not written, or the details in the comic would be lost: its ComicInfo.xml can't be read: %w", err)
	}
	p.old, p.set = old, detailsFor(src, was)
	if p.set.PageCount, err = pageCount(p.path); err != nil {
		return nil, err
	}

	before, after := was.Fields(), p.set.Fields()
	for _, f := range metadata.FieldOrder {
		if after[f] != "" && after[f] != before[f] {
			p.Changes = append(p.Changes, Change{f, before[f], after[f]})
		}
	}
	if len(p.Changes) > 0 && !isCBZ && !named {
		p.NewFilename = strings.TrimSuffix(src.Filename, filepath.Ext(src.Filename)) + ".cbz"
	}
	return p, nil
}

func pageCount(path string) (int, error) {
	r, err := archive.Open(path)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	return r.PageCount(), nil
}

// detailsFor is what goes into a comic whose own details are was: what someone
// typed, else what the match says of this very issue. What LCS only has from
// another comic of the series, or guessed from a name, only fills what is
// empty or was written by LCS before. Fields that are empty here stay as they are in the file.
func detailsFor(src *store.WritebackSource, was *metadata.ComicInfo) *metadata.ComicInfo {
	own := func(field, is string) bool { return is != "" && is != src.Wrote[field] }
	fill := func(field, is, value string) string {
		if own(field, is) {
			return ""
		}
		return value
	}
	ci := &metadata.ComicInfo{
		Series: src.SeriesName,
		Number: src.Number,
		Title:  src.Title,
		// Enrichment keeps ComicVine HTML verbatim; files get plain text, as the API serves.
		Summary:   comicvine.StripToLine(src.Summary),
		Format:    canonicalFormat(src.Format),
		Publisher: src.Publisher,
		Genre:     strings.Join(src.Genres, ", "),
		Year:      src.CoverYear,
		Month:     src.CoverMonth,
		Day:       src.CoverDay,
	}
	if !src.SeriesKnown {
		ci.Series = fill("Series", was.Series, ci.Series)
	}
	if !src.NumberTyped && parse.NormalizeNumber(was.Number) == parse.NormalizeNumber(ci.Number) {
		ci.Number = fill("Number", was.Number, ci.Number) // "001" is as good
	}
	if !src.FormatTyped {
		ci.Format = fill("Format", was.Format, ci.Format)
	}
	if !src.PublisherKnown {
		ci.Publisher = fill("Publisher", was.Publisher, ci.Publisher)
	}
	// Other apps tell two series of one name apart by it.
	if src.StartYear > 0 {
		ci.Volume = fill("Volume", was.Volume, fmt.Sprint(src.StartYear))
	}
	// Match dates are often a year only. With the day of another date they would
	// make one that nobody ever said. No date at all is no date: the year that the
	// series began isn't the year of a later issue.
	if ci.Month == 0 && was.Month > 0 || ci.Day == 0 && was.Day > 0 {
		ci.Year, ci.Month, ci.Day = 0, 0, 0
	}

	applyCredits(ci, src.Creators)
	// A writer typed for a series fills the comics that name none, and takes the
	// place of what LCS wrote. A comic that names its own keeps them.
	ofSeries := func(value, typed, field, is string) string {
		if typed != "" && own(field, is) {
			return ""
		}
		return value
	}
	ci.Writer = ofSeries(ci.Writer, src.SeriesWriter, "Writer", was.Writer)
	ci.Penciller = ofSeries(ci.Penciller, src.SeriesPenciller, "Penciller", was.Penciller)
	ci.Writer = cmp.Or(src.IssueWriter, ci.Writer)
	ci.Penciller = cmp.Or(src.IssuePenciller, ci.Penciller)
	for field, names := range src.People {
		if names != "" { // nothing is ever taken out of a comic
			TypeInto(ci, map[string]string{field: names})
		}
	}
	return ci
}

// Reason is a planning error for a person.
func Reason(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "The comic's file isn't there."
	}
	if errors.Is(err, fs.ErrPermission) {
		return "LCS may not read the comic's file."
	}
	return "The details in this comic can't be read in full, so LCS leaves the file as it is."
}

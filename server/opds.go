package server

// OPDS 1.2 catalog with OPDS-PSE page streaming, under /opds/. Feed
// generation lives in the opds package; this file maps the library onto it.
//
// Feeds:
//
//	/opds/                 navigation root
//	/opds/series           all series (navigation)
//	/opds/series/{id}      issues of one series (acquisition)
//	/opds/recent           recently added series (navigation)
//	/opds/reading          in-progress issues (acquisition)
//	/opds/search?q=        series search (navigation), or issues when no series matches
//	/opds/search/issues?q= issue search (acquisition)
//	/opds/opensearch.xml   OpenSearch description for /opds/search
//	/opds/download/{id}    raw CBZ/CBR/PDF/ePUB download (records the KOReader digest)
//
// and the shelves in opds_shelves.go. Every feed but the root, recent and
// reading comes 100 entries at a time (?page=N), with next and previous links.
//
// Pages stream from the existing /comics/{id}/pages/{num} endpoint (0-based,
// matching OPDS-PSE's {pageNumber}); covers from /comics/{id}/cover and
// /library/{id}/cover. Links are absolute paths, so a reverse proxy that
// mounts Gutter under a sub-path is not supported.

import (
	"cmp"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/opds"
	"github.com/rthaines211/gutter-server/store"
)

const (
	opdsPageSize    = 100
	opdsRecentLimit = 50
)

func writeOPDS(w http.ResponseWriter, f opds.Feed) {
	out, err := f.Marshal()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", f.ContentType())
	w.Write(out)
}

// opdsCommonLinks are the start/search links every feed carries.
func opdsCommonLinks(self, selfType string) []opds.Link {
	return []opds.Link{
		{Rel: opds.RelSelf, Href: self, Type: selfType},
		{Rel: opds.RelStart, Href: "/opds/", Type: opds.TypeNavigation, Title: "LCS"},
		{Rel: opds.RelSearch, Href: "/opds/opensearch.xml", Type: opds.TypeOpenSearch, Title: "Search"},
	}
}

// opdsShelfID is the id of a shelf on the root. SpinRack can read a catalog
// like this one too, and takes every shelf for a series unless its title, id or
// address has a word such as "collection" in it. Without that, a comic on Next
// Up would leave its own series there, on every SpinRack that is out.
func opdsShelfID(name string) string { return "urn:gutter:collection-shelf:" + name }

// HandleOPDSRoot serves the navigation root. The shelves that depend on what
// someone has made or read are there only when something is on them.
func (s *Server) HandleOPDSRoot(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	nav := func(id, title, content, href, typ string, rel string) opds.Entry {
		return opds.Entry{
			ID: id, Title: title, Updated: now, Content: content,
			Links: []opds.Link{{Rel: rel, Href: href, Type: typ}},
		}
	}
	entries := []opds.Entry{
		nav("urn:gutter:reading", "Continue reading", "Issues you have started", "/opds/reading", opds.TypeAcquisition, opds.RelSubsection),
	}
	if !isGuest(r) {
		entries = append(entries, nav(opdsShelfID("next-up"), "Next up", "The next issue of each series you are reading", "/opds/next-up", opds.TypeAcquisition, opds.RelSubsection))
	}
	entries = append(entries,
		nav("urn:gutter:recent", "Recently added", "Newest series in the library", "/opds/recent", opds.TypeNavigation, opds.RelSortNew),
		nav("urn:gutter:series", "All series", "Every series, A to Z", "/opds/series", opds.TypeNavigation, opds.RelSubsection),
	)
	shelves, err := s.opdsShelves(r)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	for _, sh := range shelves {
		entries = append(entries, nav(opdsShelfID(sh.name), sh.title, sh.about, "/opds/"+sh.name, opds.TypeNavigation, opds.RelSubsection))
	}
	writeOPDS(w, opds.Feed{
		ID:      "urn:gutter:root",
		Title:   "LCS",
		Updated: now,
		Links:   opdsCommonLinks("/opds/", opds.TypeNavigation),
		Entries: entries,
	})
}

// opdsPaged is a feed of total entries that shows one page of them: r's ?page=,
// from start to end. path is the feed's address without the page, which can
// have a query of its own.
func opdsPaged(r *http.Request, id, title, path, up, typ string, total int) (f opds.Feed, start, end int) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	// One past the last is empty, and so is every page after it.
	page = max(1, min(page, total/opdsPageSize+2))
	start = min((page-1)*opdsPageSize, total)
	end = min(start+opdsPageSize, total)
	at := func(n int) string {
		switch {
		case n == 1:
			return path
		case strings.Contains(path, "?"):
			return path + "&page=" + strconv.Itoa(n)
		}
		return path + "?page=" + strconv.Itoa(n)
	}
	f = opds.Feed{
		ID: id, Title: title,
		Links:        append(opdsCommonLinks(at(page), typ), opds.Link{Rel: opds.RelUp, Href: up, Type: opds.TypeNavigation}),
		TotalResults: total,
		ItemsPerPage: opdsPageSize,
		StartIndex:   start + 1,
	}
	if page > 1 {
		f.Links = append(f.Links, opds.Link{Rel: opds.RelPrevious, Href: at(page - 1), Type: typ})
	}
	if end < total {
		f.Links = append(f.Links, opds.Link{Rel: opds.RelNext, Href: at(page + 1), Type: typ})
	}
	return f, start, end
}

// opdsAllSeries is every series as the Library shows it, what a match or
// someone's own typing says included, or those that are lent to who asks.
func (s *Server) opdsAllSeries(r *http.Request) ([]store.Series, error) {
	all, err := s.Store.ListShownSeries()
	if err != nil {
		return nil, err
	}
	all = lentTo(r).only(all)
	extras := s.enrichmentExtras()
	for i, sr := range all {
		if e, ok := extras[sr.ID]; ok {
			all[i] = mergeSeries(sr, e)
		}
	}
	return all, nil
}

// writeOPDSSeries answers with one page of a list of series.
func writeOPDSSeries(w http.ResponseWriter, r *http.Request, id, title, path, up string, list []store.Series) {
	f, start, end := opdsPaged(r, id, title, path, up, opds.TypeNavigation, len(list))
	f.Updated = latestSeriesUpdate(list)
	for _, sr := range list[start:end] {
		f.Entries = append(f.Entries, opdsSeriesEntry(r, sr))
	}
	writeOPDS(w, f)
}

// opdsSeriesEntry is a navigation entry pointing at a series' acquisition feed.
func opdsSeriesEntry(r *http.Request, sr store.Series) opds.Entry {
	content := opdsCount(sr.IssueCount, "issue")
	if sr.Publisher != "" {
		content += " · " + sr.Publisher
	}
	if sr.Year > 0 {
		content += " · " + strconv.Itoa(sr.Year)
	}
	// KOReader puts the writer beside the title. Thorium takes what has a writer
	// for a book, and a series then can't be opened.
	var authors []string
	if fromKOReader(r) {
		authors = []string{sr.Writer}
	} else if sr.Writer != "" {
		content += " · " + sr.Writer
	}
	return opds.Entry{
		ID:      "urn:gutter:series:" + sr.ID,
		Title:   sr.Name,
		Updated: sr.UpdatedAt,
		Authors: authors,
		Content: content,
		Links: []opds.Link{
			{Rel: opds.RelSubsection, Href: "/opds/series/" + sr.ID, Type: opds.TypeAcquisition},
			{Rel: opds.RelImage, Href: "/library/" + sr.ID + "/cover", Type: opds.TypeJPEG},
			{Rel: opds.RelThumbnail, Href: "/library/" + sr.ID + "/cover", Type: opds.TypeJPEG},
		},
	}
}

// HandleOPDSSeriesList serves every series, paged.
func (s *Server) HandleOPDSSeriesList(w http.ResponseWriter, r *http.Request) {
	all, err := s.opdsAllSeries(r)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeOPDSSeries(w, r, "urn:gutter:series", "All series", "/opds/series", "/opds/", all)
}

func latestSeriesUpdate(list []store.Series) time.Time {
	var t time.Time
	for _, sr := range list {
		if sr.UpdatedAt.After(t) {
			t = sr.UpdatedAt
		}
	}
	return t
}

// HandleOPDSRecent serves the newest series by add date.
func (s *Server) HandleOPDSRecent(w http.ResponseWriter, r *http.Request) {
	all, err := s.opdsAllSeries(r)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].CreatedAt.After(all[j].CreatedAt) })
	if len(all) > opdsRecentLimit {
		all = all[:opdsRecentLimit]
	}
	f := opds.Feed{
		ID:      "urn:gutter:recent",
		Title:   "Recently added",
		Updated: latestSeriesUpdate(all),
		Links:   append(opdsCommonLinks("/opds/recent", opds.TypeNavigation), opds.Link{Rel: opds.RelUp, Href: "/opds/", Type: opds.TypeNavigation}),
	}
	for _, sr := range all {
		e := opdsSeriesEntry(r, sr)
		if !sr.CreatedAt.IsZero() {
			e.Updated = sr.CreatedAt
		}
		f.Entries = append(f.Entries, e)
	}
	writeOPDS(w, f)
}

// HandleOPDSSearch matches series by name, writer or publisher, with an entry
// that leads to the issues that match. When no series does ("batman 12") it
// gives those issues themselves. Never both in one feed: the rules keep lists of
// feeds and of comics apart, and some apps show only one kind.
func (s *Server) HandleOPDSSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	all, err := s.opdsAllSeries(r)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	issues, err := s.opdsFindIssues(r, q)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	matches := opdsFilterSeries(all, q)
	id, title, path := "urn:gutter:search:"+url.PathEscape(q), "Search: "+q, "/opds/search?q="+url.QueryEscape(q)
	if len(matches) == 0 && len(issues) > 0 {
		s.writeOPDSIssues(w, r, id, title, path, "/opds/", time.Time{}, issues)
		return
	}
	f, start, end := opdsPaged(r, id, title, path, "/opds/", opds.TypeNavigation, len(matches))
	f.Updated = latestSeriesUpdate(matches)
	for _, sr := range matches[start:end] {
		f.Entries = append(f.Entries, opdsSeriesEntry(r, sr))
	}
	if len(issues) > 0 && end == len(matches) && start < end {
		f.Entries = append(f.Entries, opds.Entry{
			ID: "urn:gutter:search-issues:" + url.PathEscape(q), Title: "Issues: " + q, Updated: f.Updated,
			Content: opdsCount(len(issues), "issue"),
			Links:   []opds.Link{{Rel: opds.RelSubsection, Href: "/opds/search/issues?q=" + url.QueryEscape(q), Type: opds.TypeAcquisition}},
		})
	}
	writeOPDS(w, f)
}

// HandleOPDSSearchIssues matches single issues.
func (s *Server) HandleOPDSSearchIssues(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	issues, err := s.opdsFindIssues(r, q)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.writeOPDSIssues(w, r, "urn:gutter:search-issues:"+url.PathEscape(q), "Issues: "+q,
		"/opds/search/issues?q="+url.QueryEscape(q), "/opds/search?q="+url.QueryEscape(q), time.Time{}, issues)
}

// opdsFindIssues is the comics that match q ("batman 12", "batman #12"), those
// with that very number first: 12 is also in 112 and in 2012.
func (s *Server) opdsFindIssues(r *http.Request, q string) ([]string, error) {
	words := strings.Fields(q)
	numbers := map[string]bool{}
	for i, w := range words {
		w = strings.TrimPrefix(w, "#")
		words[i] = w
		if w != "" && w[0] >= '0' && w[0] <= '9' {
			numbers[plainNumber(w)] = true
		}
	}
	hits, err := s.Store.SearchIssues(strings.Join(words, " "), math.MaxInt)
	if err != nil {
		return nil, err
	}
	var exact, rest []string
	l := lentTo(r)
	for _, h := range hits {
		if !l.shows(h.SeriesID) {
			continue
		}
		if h.Number != "" && numbers[plainNumber(h.Number)] {
			exact = append(exact, h.ID)
		} else {
			rest = append(rest, h.ID)
		}
	}
	return append(exact, rest...), nil
}

// plainNumber is an issue number without the zeros in front.
func plainNumber(n string) string {
	if t := strings.TrimLeft(n, "0"); t != "" && t[0] >= '0' && t[0] <= '9' {
		return strings.ToLower(t)
	}
	return strings.ToLower(n)
}

func opdsCount(n int, what string) string {
	if n != 1 && what != "series" {
		what += "s"
	}
	return strconv.Itoa(n) + " " + what
}

// opdsFilterSeries returns series where every query word appears in the name,
// writer or publisher (ignoring capitals and accents). An empty query matches nothing.
func opdsFilterSeries(all []store.Series, q string) []store.Series {
	words := strings.Fields(parse.Fold(q))
	if len(words) == 0 {
		return nil
	}
	var out []store.Series
	for _, sr := range all {
		hay := parse.Fold(sr.Name + " " + sr.Writer + " " + sr.Publisher)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, sr)
		}
	}
	return out
}

// HandleOPDSOpenSearch serves the OpenSearch description.
func (s *Server) HandleOPDSOpenSearch(w http.ResponseWriter, r *http.Request) {
	out, err := opds.OpenSearchDescription("LCS", "Search LCS series and issues",
		"/opds/search?q="+opds.SearchTermsTemplate, opds.TypeNavigation)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", opds.OpenSearchContentType)
	w.Write(out)
}

// HandleOPDSSeries serves one series' issues as publications.
func (s *Server) HandleOPDSSeries(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sr, err := s.Store.GetShownSeries(id)
	if err != nil || sr == nil {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	var ids []string
	for _, g := range s.issueGroups(sr) {
		for _, iss := range g.issues {
			ids = append(ids, iss.ID)
		}
	}
	s.writeOPDSIssues(w, r, "urn:gutter:series:"+id, sr.Name, "/opds/series/"+id, "/opds/series", sr.UpdatedAt, ids)
}

// writeOPDSIssues answers with one page of a list of comics. A zero updated is
// the newest of the comics shown.
func (s *Server) writeOPDSIssues(w http.ResponseWriter, r *http.Request, id, title, path, up string, updated time.Time, ids []string) {
	f, start, end := opdsPaged(r, id, title, path, up, opds.TypeAcquisition, len(ids))
	f.Entries = s.opdsIssueEntries(r, ids[start:end])
	f.Updated = updated
	if updated.IsZero() {
		for _, e := range f.Entries {
			if e.Updated.After(f.Updated) {
				f.Updated = e.Updated
			}
		}
	}
	writeOPDS(w, f)
}

// opdsIssueEntries is the entries of comics from anywhere in the library, in the
// order given. One that isn't in the library any more is left out.
func (s *Server) opdsIssueEntries(r *http.Request, ids []string) []opds.Entry {
	progress := map[string]store.Progress{}
	if !isGuest(r) {
		if p, err := s.Store.GetProgressForComics(ids); err == nil {
			progress = p
		}
	}
	type shelf struct {
		series store.Series
		issues map[string]store.Issue
		extras map[string]store.IssueEnrichment
		annual map[string]bool // in a series that has regular issues too
	}
	shelves := map[string]*shelf{}
	load := func(seriesID string) *shelf {
		sr, err := s.Store.GetSeries(seriesID)
		if err != nil || sr == nil {
			return nil
		}
		if e, err := s.Store.GetSeriesEnrichment(seriesID); err == nil {
			*sr = mergeSeries(*sr, extrasOf(*e))
		}
		issues, err := s.Store.ListIssues(seriesID)
		if err != nil {
			return nil
		}
		sh := &shelf{series: *sr, issues: map[string]store.Issue{}, annual: map[string]bool{}}
		if sh.extras, err = s.Store.ListIssueDetails(seriesID); err != nil {
			sh.extras = nil
		}
		folder := store.SeriesFolderName(sr)
		for _, iss := range issues {
			sh.issues[iss.ID] = iss
			if isAnnualIssue(iss, folder) {
				sh.annual[iss.ID] = true
			}
		}
		if len(sh.annual) == len(issues) {
			clear(sh.annual) // a series of annuals says so in its name
		}
		return sh
	}
	narrow := fromKOReader(r)
	entries := make([]opds.Entry, 0, len(ids))
	for _, id := range ids {
		seriesID, err := s.Store.SeriesIDForComic(id)
		if err != nil {
			continue
		}
		sh, ok := shelves[seriesID]
		if !ok {
			sh = load(seriesID)
			shelves[seriesID] = sh
		}
		if sh == nil {
			continue
		}
		iss, ok := sh.issues[id]
		if !ok {
			continue
		}
		sr := sh.series
		if sh.annual[id] {
			sr.Name += " Annual"
		}
		var p *store.Progress
		if pr, ok := progress[id]; ok {
			p = &pr
		}
		var ie *store.IssueEnrichment
		if e, ok := sh.extras[id]; ok {
			ie = &e
		}
		entries = append(entries, s.opdsIssueEntry(sr, iss, ie, p, narrow))
	}
	return entries
}

// fromKOReader reports whether KOReader asks, which is what e-readers run. Only
// it gets page links with OPDS-PSE's optional {maxWidth}, for pages no wider
// than the screen. SpinRack knows a comic from another server by its page link,
// and other apps may too: a new link would lose their places.
func fromKOReader(r *http.Request) bool {
	return strings.Contains(r.UserAgent(), "KOReader/")
}

// HandleOPDSReading serves in-progress issues, most recent first.
func (s *Server) HandleOPDSReading(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListInProgress()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if isGuest(r) {
		list = nil
	}
	f := opds.Feed{
		ID:    "urn:gutter:reading",
		Title: "Continue reading",
		Links: append(opdsCommonLinks("/opds/reading", opds.TypeAcquisition),
			opds.Link{Rel: opds.RelUp, Href: "/opds/", Type: opds.TypeNavigation}),
	}
	ids := make([]string, len(list))
	for i, p := range list {
		ids[i] = p.ComicID
		if p.UpdatedAt.After(f.Updated) {
			f.Updated = p.UpdatedAt
		}
	}
	f.Entries = s.opdsIssueEntries(r, ids)
	writeOPDS(w, f)
}

// opdsIssueTitle is "Series #N", falling back to the file name.
func opdsIssueTitle(sr store.Series, iss store.Issue) string {
	if iss.Number != "" {
		return sr.Name + " #" + iss.Number
	}
	return strings.TrimSuffix(iss.Filename, filepath.Ext(iss.Filename))
}

// opdsIssueEntry builds a publication entry: acquisition, cover, and (when the
// page count is known) an OPDS-PSE stream link.
func (s *Server) opdsIssueEntry(sr store.Series, iss store.Issue, ie *store.IssueEnrichment, p *store.Progress, narrow bool) opds.Entry {
	e := opds.Entry{
		ID:      "urn:gutter:comic:" + iss.ID,
		Title:   opdsIssueTitle(sr, iss),
		Updated: sr.UpdatedAt,
		Authors: splitCreators(cmp.Or(iss.Writer, matchedWriter(ie), sr.Writer)),
		Links: []opds.Link{
			{Rel: opds.RelAcquisition, Href: "/opds/download/" + iss.ID, Type: opds.MimeForExt(filepath.Ext(iss.Filename))},
			{Rel: opds.RelImage, Href: "/comics/" + iss.ID + "/cover", Type: opds.TypeJPEG},
			{Rel: opds.RelThumbnail, Href: "/comics/" + iss.ID + "/cover", Type: opds.TypeJPEG},
		},
	}
	if sr.Year > 0 {
		e.Issued = strconv.Itoa(sr.Year)
	}
	if ie != nil {
		if ie.Title != "" {
			e.Title += ": " + ie.Title
		}
		e.Summary = comicvine.StripHTML(ie.Summary)
		if ie.CoverDate != "" {
			e.Issued = ie.CoverDate
		}
	}
	var lastRead *int
	var lastReadDate time.Time
	if p != nil {
		if p.UpdatedAt.After(e.Updated) {
			e.Updated = p.UpdatedAt
		}
		lastReadDate = p.UpdatedAt
	}
	if count := s.opdsPageCount(iss.ID, iss.Filename, p); count > 0 {
		if p != nil {
			lr := min(max(p.CurrentPage, 0), count-1)
			lastRead = &lr
		}
		pages := "/comics/" + iss.ID + "/pages/" + opds.PageNumberTemplate
		if narrow {
			pages += "?width=" + opds.MaxWidthTemplate
		}
		e.Links = append(e.Links, opds.StreamLink(pages, count, lastRead, lastReadDate))
	}
	return e
}

// matchedWriter is who wrote a comic by its match, "" when that names no one.
func matchedWriter(ie *store.IssueEnrichment) string {
	if ie == nil {
		return ""
	}
	return creatorsByJob(readCreators(ie.Creators), store.WriterJob)
}

// opdsPageCountKey has the file's stamp: a complete copy can come in its place.
func (s *Server) opdsPageCountKey(id string) string {
	f := s.Store.IssueStamp(id)
	return fmt.Sprintf("opds:pages:%s:%d:%d", id, f.Size, f.MTime)
}

// keepPageCount has a comic counted once, and not at every visit. What a scan
// noted of the file is in the library; the cache is for a file it didn't see.
func (s *Server) keepPageCount(id, path string, n int) {
	if n <= 0 {
		return
	}
	if err := s.Store.NotePages(id, n, statStamp(path)); err != nil {
		log.Printf("noting the pages of %s: %v", path, err)
	}
	if s.Cache != nil {
		s.Cache.Set(s.opdsPageCountKey(id), n)
	}
}

// opdsPageCount returns an issue's page count without slow work: the one kept
// in the library, a cached one, then (not for CBR) opening the file, which reads
// just its index, then the reader's own total from reading progress. CBR, CB7
// and CBT counts aren't computed here because opening one may extract the whole
// archive; before the scan has counted those, they get a PSE link once they've
// been opened (progress or cache), and are always downloadable.
func (s *Server) opdsPageCount(id, filename string, p *store.Progress) int {
	if n := s.Store.FilePages(id); n > 0 {
		return n
	}
	if s.Cache != nil {
		if v, ok := s.Cache.Get(s.opdsPageCountKey(id)); ok {
			if n, ok := v.(int); ok {
				return n
			}
		}
	}
	total := 0 // as a reader saw it, which an older LCS could have told wrong
	if p != nil {
		total = p.TotalPages
	}
	if problem, n := s.Store.FileProblem(id); problem != "" { // it was opened, and is still the same file
		return cmp.Or(n, total)
	}
	abs, err := s.resolveComicPath(id)
	if err != nil {
		return total
	}
	if !archive.IsCBZ(abs) && !archive.IsPDF(filename) && !archive.IsEPUB(filename) {
		return total
	}
	zr, err := archive.Open(abs)
	if err != nil {
		return total
	}
	n := zr.PageCount()
	zr.Close()
	s.keepPageCount(id, abs, n)
	return n
}

// HandleOPDSDownload serves the raw archive and, on the way, records the
// file's KOReader digests so kosync can match it without a library scan.
func (s *Server) HandleOPDSDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if abs, err := s.resolveComicPath(id); err == nil && bringHere(abs) == nil {
		if doc, err := kosyncDocumentFor(id, abs); err == nil {
			if err := s.Store.UpsertKosyncDocument(doc); err != nil {
				log.Printf("opds: recording kosync digest for %s: %v", id, err)
			}
		}
	}
	s.HandleDownloadComic(w, r)
}

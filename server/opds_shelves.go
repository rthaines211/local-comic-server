package server

// The catalog's shelves: what someone is reading next, the lists they made, and
// the library by publisher, writer and year. See opds.go.
//
//	/opds/next-up            the next issue of each series being read (acquisition)
//	/opds/collections[/{id}] collections, and the series in one
//	/opds/queues[/{id}]      queues, and the series in one, in its order
//	/opds/arcs[/{id}]        story arcs and reading orders, and the issues of one
//	/opds/publishers[?name=] publishers, and the series of one
//	/opds/writers[?name=]    writers, and the series of one
//	/opds/years[?name=]      years, and the series that began in one

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/match/parse"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/opds"
	"github.com/rthaines211/gutter-server/store"
)

// opdsShelf is a shelf on the root that holds other lists. name is also its
// address below /opds/.
type opdsShelf struct{ name, title, about string }

// opdsShelves is the shelves that have something on them.
func (s *Server) opdsShelves(r *http.Request) ([]opdsShelf, error) {
	var out []opdsShelf
	collections, err := s.Store.ListCollections()
	if err != nil {
		return nil, err
	}
	if len(collections) > 0 {
		out = append(out, opdsShelf{"collections", "Collections", "Series you put together"})
	}
	if lentTo(r) == nil { // they name series that a visitor doesn't get
		queues, err := s.Store.ListQueues()
		if err != nil {
			return nil, err
		}
		if len(queues) > 0 {
			out = append(out, opdsShelf{"queues", "Queues", "Series you lined up to read, in order"})
		}
		arcs, _, err := s.opdsArcs()
		if err != nil {
			return nil, err
		}
		if len(arcs) > 0 {
			out = append(out, opdsShelf{"arcs", "Story arcs", "Stories that run through several series, in reading order"})
		}
	}
	all, err := s.opdsAllSeries(r)
	if err != nil {
		return nil, err
	}
	for _, by := range []opdsBy{byPublisher, byWriter, byYear} {
		if slices.ContainsFunc(all, func(sr store.Series) bool { return len(by.of(sr)) > 0 }) {
			out = append(out, by.opdsShelf)
		}
	}
	return out, nil
}

// opdsList is one entry of a shelf: a list, and where it is.
type opdsList struct {
	id, title, about, href, typ, cover string
	updated                            time.Time
}

// writeOPDSLists answers with one page of a shelf's lists.
func writeOPDSLists(w http.ResponseWriter, r *http.Request, sh opdsShelf, lists []opdsList) {
	f, start, end := opdsPaged(r, opdsShelfID(sh.name), sh.title, "/opds/"+sh.name, "/opds/", opds.TypeNavigation, len(lists))
	for _, l := range lists {
		if l.updated.After(f.Updated) {
			f.Updated = l.updated
		}
	}
	for _, l := range lists[start:end] {
		e := opds.Entry{
			ID: l.id, Title: l.title, Content: l.about, Updated: l.updated,
			Links: []opds.Link{{Rel: opds.RelSubsection, Href: l.href, Type: l.typ}},
		}
		if l.cover != "" {
			e.Links = append(e.Links,
				opds.Link{Rel: opds.RelImage, Href: l.cover, Type: opds.TypeJPEG},
				opds.Link{Rel: opds.RelThumbnail, Href: l.cover, Type: opds.TypeJPEG})
		}
		f.Entries = append(f.Entries, e)
	}
	writeOPDS(w, f)
}

// opdsSeriesOf is the series with these ids, in their order. One of annuals that
// is shown in another series gives that one.
func (s *Server) opdsSeriesOf(r *http.Request, ids []string) ([]store.Series, error) {
	all, err := s.opdsAllSeries(r)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]store.Series, len(all))
	for _, sr := range all {
		byID[sr.ID] = sr
	}
	var out []store.Series
	for _, id := range s.shownIn(ids) {
		if sr, ok := byID[id]; ok {
			out = append(out, sr)
		}
	}
	return out, nil
}

// opdsSeriesList is the entry of a list of series somebody made.
func (s *Server) opdsSeriesList(kind, id, name string, updated time.Time, ids []string) opdsList {
	ids = s.shownIn(ids)
	l := opdsList{
		id: "urn:gutter:" + kind + ":" + url.PathEscape(id), title: name, about: opdsCount(len(ids), "series"),
		href: "/opds/" + kind + "/" + url.PathEscape(id), typ: opds.TypeNavigation, updated: updated,
	}
	if len(ids) > 0 {
		l.cover = "/library/" + ids[0] + "/cover"
	}
	return l
}

func (s *Server) HandleOPDSCollections(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListCollections()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	var lists []opdsList
	for _, c := range list {
		if !lentTo(r).showsCollection(c.ID) {
			continue
		}
		ids, err := s.Store.ListCollectionSeriesIDs(c.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		lists = append(lists, s.opdsSeriesList("collections", strconv.Itoa(c.ID), c.Name, c.UpdatedAt, ids))
	}
	writeOPDSLists(w, r, opdsShelf{name: "collections", title: "Collections"}, lists)
}

func (s *Server) HandleOPDSCollection(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "collection not found")
		return
	}
	c, err := s.Store.GetCollection(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "collection not found")
		return
	}
	ids, err := s.Store.ListCollectionSeriesIDs(id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.writeOPDSListed(w, r, "collections", strconv.Itoa(id), c.Name, ids)
}

func (s *Server) HandleOPDSQueues(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListQueues()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	var lists []opdsList
	for _, q := range list {
		ids, err := s.Store.ListQueueSeriesIDs(q.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		lists = append(lists, s.opdsSeriesList("queues", q.ID, q.Name, q.UpdatedAt, ids))
	}
	writeOPDSLists(w, r, opdsShelf{name: "queues", title: "Queues"}, lists)
}

func (s *Server) HandleOPDSQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	list, err := s.Store.ListQueues()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	i := slices.IndexFunc(list, func(q store.Queue) bool { return q.ID == id })
	if i < 0 {
		writeJSONError(w, http.StatusNotFound, "queue not found")
		return
	}
	ids, err := s.Store.ListQueueSeriesIDs(id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.writeOPDSListed(w, r, "queues", id, list[i].Name, ids)
}

// writeOPDSListed answers with the series of one list somebody made.
func (s *Server) writeOPDSListed(w http.ResponseWriter, r *http.Request, kind, id, name string, ids []string) {
	series, err := s.opdsSeriesOf(r, ids)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	id = url.PathEscape(id)
	writeOPDSSeries(w, r, "urn:gutter:"+kind+":"+id, name, "/opds/"+kind+"/"+id, "/opds/"+kind, series)
}

// opdsArcs is the story arcs with comics in the library, and the comics of each.
func (s *Server) opdsArcs() ([]store.Arc, map[string][]string, error) {
	all, err := s.Store.ListArcsUpdatedSince(0)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]string, len(all))
	for i, a := range all {
		ids[i] = a.ID
	}
	issues, err := s.Store.ListIssueIDsForArcs(ids)
	if err != nil {
		return nil, nil, err
	}
	listed, err := s.Store.ListIssueIDs()
	if err != nil {
		return nil, nil, err
	}
	shown := make(map[string]bool, len(listed))
	for _, id := range listed {
		shown[id] = true
	}
	for id, comics := range issues {
		issues[id] = slices.DeleteFunc(comics, func(id string) bool { return !shown[id] })
	}
	return slices.DeleteFunc(all, func(a store.Arc) bool { return len(issues[a.ID]) == 0 }), issues, nil
}

func (s *Server) HandleOPDSArcs(w http.ResponseWriter, r *http.Request) {
	arcs, issues, err := s.opdsArcs()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	var lists []opdsList
	for _, a := range arcs {
		about := opdsCount(len(issues[a.ID]), "issue")
		if a.Publisher != "" {
			about += " · " + a.Publisher
		}
		if a.StartYear > 0 {
			about += " · " + strconv.Itoa(a.StartYear)
		}
		lists = append(lists, opdsList{
			id: "urn:gutter:arcs:" + url.PathEscape(a.ID), title: a.Name, about: about, updated: a.UpdatedAt,
			href: "/opds/arcs/" + url.PathEscape(a.ID), typ: opds.TypeAcquisition,
			cover: "/comics/" + issues[a.ID][0] + "/cover",
		})
	}
	writeOPDSLists(w, r, opdsShelf{name: "arcs", title: "Story arcs"}, lists)
}

func (s *Server) HandleOPDSArc(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	arcs, issues, err := s.opdsArcs()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	i := slices.IndexFunc(arcs, func(a store.Arc) bool { return a.ID == id })
	if i < 0 {
		writeJSONError(w, http.StatusNotFound, "story arc not found")
		return
	}
	s.writeOPDSIssues(w, r, "urn:gutter:arcs:"+url.PathEscape(id), arcs[i].Name, "/opds/arcs/"+url.PathEscape(id), "/opds/arcs", arcs[i].UpdatedAt, issues[id])
}

// opdsBy is a shelf that has the library by something series have.
type opdsBy struct {
	opdsShelf
	of func(store.Series) []string
}

var (
	byPublisher = opdsBy{opdsShelf{"publishers", "Publishers", "Series by publisher"}, func(sr store.Series) []string {
		if p := metadata.OnePublisher(sr.Publisher); p != "" {
			return []string{p}
		}
		return nil
	}}
	byWriter = opdsBy{opdsShelf{"writers", "Writers", "Series by writer"}, func(sr store.Series) []string {
		return splitCreators(sr.Writer)
	}}
	byYear = opdsBy{opdsShelf{"years", "Years", "Series by the year they began"}, func(sr store.Series) []string {
		if sr.Year > 0 {
			return []string{strconv.Itoa(sr.Year)}
		}
		return nil
	}}
)

func (s *Server) HandleOPDSPublishers(w http.ResponseWriter, r *http.Request) {
	s.writeOPDSBy(w, r, byPublisher)
}

func (s *Server) HandleOPDSWriters(w http.ResponseWriter, r *http.Request) {
	s.writeOPDSBy(w, r, byWriter)
}

func (s *Server) HandleOPDSYears(w http.ResponseWriter, r *http.Request) {
	s.writeOPDSBy(w, r, byYear)
}

// writeOPDSBy answers with what is on such a shelf, or, with ?name=, the series
// under one name. Names go in the query, because a proxy may not leave a slash
// in a path alone.
func (s *Server) writeOPDSBy(w http.ResponseWriter, r *http.Request, by opdsBy) {
	all, err := s.opdsAllSeries(r)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	id := func(name string) string { return "urn:gutter:" + by.name + ":" + url.PathEscape(name) }
	href := func(name string) string { return "/opds/" + by.name + "?name=" + url.QueryEscape(name) }
	if name := r.URL.Query().Get("name"); name != "" {
		series := slices.DeleteFunc(all, func(sr store.Series) bool { return !slices.Contains(by.of(sr), name) })
		writeOPDSSeries(w, r, id(name), name, href(name), "/opds/"+by.name, series)
		return
	}
	under := map[string][]store.Series{}
	for _, sr := range all {
		names := by.of(sr)
		slices.Sort(names)
		for _, name := range slices.Compact(names) {
			under[name] = append(under[name], sr)
		}
	}
	lists := make([]opdsList, 0, len(under))
	for name, series := range under {
		lists = append(lists, opdsList{
			id: id(name), title: name, about: opdsCount(len(series), "series"), href: href(name),
			typ: opds.TypeNavigation, updated: latestSeriesUpdate(series),
		})
	}
	slices.SortFunc(lists, func(a, b opdsList) int {
		if by.name == byYear.name {
			return strings.Compare(b.title, a.title) // the newest first
		}
		if c := strings.Compare(parse.Fold(a.title), parse.Fold(b.title)); c != 0 {
			return c
		}
		return strings.Compare(a.title, b.title)
	})
	writeOPDSLists(w, r, by.opdsShelf, lists)
}

// HandleOPDSNextUp serves the next unread issue of each series being read, the
// series read last first.
func (s *Server) HandleOPDSNextUp(w http.ResponseWriter, r *http.Request) {
	f := opds.Feed{
		ID:    opdsShelfID("next-up"),
		Title: "Next up",
		Links: append(opdsCommonLinks("/opds/next-up", opds.TypeAcquisition),
			opds.Link{Rel: opds.RelUp, Href: "/opds/", Type: opds.TypeNavigation}),
	}
	if !isGuest(r) {
		ids, updated, err := s.nextUp(opdsRecentLimit)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		f.Updated = updated
		f.Entries = s.opdsIssueEntries(r, ids)
	}
	writeOPDS(w, f)
}

// nextUp is the comics to read next, at most limit, and when the last place was
// saved. A series whose last read issue isn't finished has none: that issue is
// what comes next, and Continue reading has it.
func (s *Server) nextUp(limit int) (ids []string, updated time.Time, err error) {
	places, err := s.Store.PlacesBySeries()
	if err != nil {
		return nil, updated, err
	}
	parents, err := s.Store.AnnualParents()
	if err != nil {
		return nil, updated, err
	}
	type reading struct {
		at       int64
		last     map[string]bool // read at that very moment: marking several does that
		finished bool
	}
	bySeries := map[string]*reading{}
	var order []string // the series, the one read last first
	for _, p := range places {
		if p.CurrentPage == 0 {
			continue // opened, or only its chapters are known
		}
		if t := time.UnixMilli(p.At); t.After(updated) {
			updated = t
		}
		id := p.SeriesID
		if parent := parents[id]; parent != "" {
			id = parent
		}
		was := bySeries[id]
		if was == nil {
			was = &reading{at: p.At, last: map[string]bool{}, finished: true}
			bySeries[id] = was
			order = append(order, id)
		}
		if p.At == was.at {
			was.last[p.ComicID] = true
			was.finished = was.finished && p.CurrentPage >= p.TotalPages
		}
	}
	for _, id := range order {
		if len(ids) == limit {
			break
		}
		reads := bySeries[id]
		if !reads.finished {
			continue
		}
		sr, err := s.Store.GetShownSeries(id)
		if err != nil || sr == nil {
			continue
		}
		next := ""
		for _, iss := range slices.Backward(ReadingOrder(s.buildIssueList(sr))) {
			if reads.last[iss.ID] {
				break
			}
			if iss.Status != "completed" {
				next = iss.ID
			}
		}
		if next != "" {
			ids = append(ids, next)
		}
	}
	return ids, updated, nil
}

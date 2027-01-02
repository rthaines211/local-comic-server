package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/rthaines211/gutter-server/server/admin"
	"github.com/rthaines211/gutter-server/store"
)

// Lending: a key (device_keys.go) for one visitor's device that opens one
// collection and nothing else, and ends by itself after lentFor. Its device is a
// guest too (guest.go): it changes nothing and sees nobody's places.
//
// What keeps the rest out of sight:
//   - A route that isn't in lentReads is refused, so a new one is at first.
//   - A route about one comic, series or collection is asked for its id first
//     (lentGate). What isn't lent is answered as if it weren't there.
//   - A route that lists things asks lentTo(r), and lists no more than that.
//
// lending_test.go asks every route for a comic that isn't lent.
//
// The collection is looked at anew for each request: a series put in it is lent
// from then on, and one taken out isn't any more.

// lentFor is how long a visitor can read.
const lentFor = 7 * 24 * time.Hour

const endedStays = 30 * 24 * time.Hour

// lentKey is what a key opens when it isn't everything.
type lentKey struct {
	Collection int `json:"collection"`
	// CollectionMade is when that one was made. After an older copy of the
	// library is put back, another collection can get the same id.
	CollectionMade int64     `json:"collection_made"`
	Until          time.Time `json:"until"`
	// Ended is kept for endedStays, so that a device that goes on asking hears why,
	// and a clock that is set back lets nobody in again.
	Ended bool `json:"ended,omitempty"`
}

type lentKeyKey struct{}
type lentSetKey struct{}

// lentSet is the series someone may see. A nil one is everybody else's: all.
type lentSet struct {
	collection store.Collection
	series     map[string]bool   // as the Library shows them
	parents    map[string]string // the series that others are shown in
}

// lentTo is what was lent to who asks, nil for everything.
func lentTo(r *http.Request) *lentSet {
	l, _ := r.Context().Value(lentSetKey{}).(*lentSet)
	return l
}

// shows says whether a series is lent, or is shown inside one that is.
func (l *lentSet) shows(seriesID string) bool {
	if l == nil {
		return true
	}
	if p := l.parents[seriesID]; p != "" {
		seriesID = p
	}
	return l.series[seriesID]
}

// only leaves in a list what is lent.
func (l *lentSet) only(all []store.Series) []store.Series {
	if l == nil {
		return all
	}
	return slices.DeleteFunc(all, func(sr store.Series) bool { return !l.shows(sr.ID) })
}

func (l *lentSet) showsCollection(id int) bool { return l == nil || l.collection.ID == id }

// lentKind is how a route is kept to what is lent.
type lentKind int

const (
	lentPlain      lentKind = iota + 1 // says nothing about anyone's comics
	lentLists                          // its handler asks lentTo
	lentNothing                        // a list that is empty for a visitor
	lentComic                          // {id} or {comicId} has to be lent
	lentSeries                         // {id} has to be lent
	lentCollection                     // {id} has to be the one
)

// lentReads is all that a visitor can ask for.
var lentReads = map[string]lentKind{
	"GET /healthz":                            lentPlain,
	"GET " + connectPath:                      lentPlain,
	"GET /settings":                           lentPlain,
	"GET /presets":                            lentPlain,
	"GET /library/events":                     lentPlain,
	"GET /reading":                            lentPlain, // empty for every guest
	"GET /opds/opensearch.xml":                lentPlain,
	"GET /{$}":                                lentLists,
	"GET /browse":                             lentLists,
	"GET /search":                             lentLists,
	"GET /sync":                               lentLists,
	"GET /library":                            lentLists,
	"GET /library/refresh/status":             lentLists,
	"GET /facets/{facet}":                     lentLists,
	"GET /collections":                        lentLists,
	"GET /opds":                               lentLists,
	"GET /opds/{$}":                           lentLists,
	"GET /opds/search":                        lentLists,
	"GET /opds/search/issues":                 lentLists,
	"GET /opds/series":                        lentLists,
	"GET /opds/recent":                        lentLists,
	"GET /opds/reading":                       lentPlain, // empty for every guest
	"GET /opds/collections":                   lentLists,
	"GET /opds/publishers":                    lentLists,
	"GET /opds/writers":                       lentLists,
	"GET /opds/years":                         lentLists,
	"GET /queues":                             lentNothing,
	"GET /smart-filters":                      lentNothing,
	"GET /comics/{id}/download":               lentComic,
	"GET /comics/{id}/info":                   lentComic,
	"GET /comics/{id}/manifest":               lentComic,
	"GET /comics/{id}/pages/{num}":            lentComic,
	"GET /comics/{id}/pages/{num}/thumbnail":  lentComic,
	"GET /comics/{id}/pages/{num}/bubbles":    lentComic,
	"GET /comics/{id}/bubbles":                lentComic,
	"GET /comics/{id}/cover":                  lentComic,
	"GET /comics/{id}/detect-chapters/status": lentComic,
	"GET /creators/issues/{comicId}":          lentComic,
	"GET /opds/download/{id}":                 lentComic,
	"GET /library/{id}":                       lentSeries,
	"GET /library/{id}/cover":                 lentSeries,
	"GET /opds/series/{id}":                   lentSeries,
	"GET /opds/collections/{id}":              lentCollection,
}

const (
	lentLooks = "This guest code opens one collection. It doesn't open this."
	lentEnded = "This guest code has ended."
)

// lentGate lets a visitor's request through to handler when it is about what
// was lent. Everybody else's goes straight on.
func (s *Server) lentGate(pattern string, handler http.HandlerFunc) http.HandlerFunc {
	kind, known := lentReads[pattern]
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := r.Context().Value(lentKeyKey{}).(*lentKey)
		if !ok {
			handler(w, r)
			return
		}
		if !known {
			writeJSONError(w, http.StatusForbidden, lentLooks)
			return
		}
		lent, err := s.lentSet(key)
		if errors.Is(err, sql.ErrNoRows) { // the collection is gone
			http.Error(w, lentEnded, http.StatusUnauthorized)
			return
		}
		if err != nil {
			writeInternalError(w, err)
			return
		}
		there := true
		switch kind {
		case lentNothing:
			writeJSON(w, []string{})
			return
		case lentComic:
			id := r.PathValue("id")
			if id == "" {
				id = r.PathValue("comicId")
			}
			// Only what the library lists: an id is a path that anyone can make.
			series, err := s.Store.SeriesIDForComic(id)
			there = err == nil && lent.shows(series)
		case lentSeries:
			there = lent.shows(r.PathValue("id"))
		case lentCollection:
			there = r.PathValue("id") == strconv.Itoa(lent.collection.ID)
		}
		if !there {
			writeJSONError(w, http.StatusNotFound, "not found")
			return
		}
		handler(w, r.WithContext(context.WithValue(r.Context(), lentSetKey{}, lent)))
	}
}

// lentSet is what a key opens now; sql.ErrNoRows when its collection is gone.
func (s *Server) lentSet(key *lentKey) (*lentSet, error) {
	c, err := s.Store.GetCollection(key.Collection)
	if err != nil {
		return nil, err
	}
	if c.CreatedAt.Unix() != key.CollectionMade {
		return nil, sql.ErrNoRows
	}
	ids, err := s.Store.ListCollectionSeriesIDs(c.ID)
	if err != nil {
		return nil, err
	}
	l := &lentSet{collection: *c, series: map[string]bool{}}
	if l.parents, err = s.Store.AnnualParents(); err != nil {
		return nil, err
	}
	hidden, err := s.Store.HiddenSeriesIDs()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if p := l.parents[id]; p != "" {
			id = p // as the collection's own page has it
		}
		if !hidden[id] {
			l.series[id] = true
		}
	}
	return l, nil
}

// lentSync leaves in a sync what is lent. All of it is there every time, because
// a series that is put in the collection didn't change itself.
func lentSync(resp *SyncResponse, l *lentSet) {
	if l == nil {
		return
	}
	resp.SeriesIDs, resp.ProgressIDs = []string{}, []string{}
	comics, publishers := map[string]bool{}, map[string]string{}
	for i := range resp.Series {
		sr := &resp.Series[i]
		sr.AnnualSuggestion = nil // can name a series that isn't lent
		resp.SeriesIDs = append(resp.SeriesIDs, sr.ID)
		for _, iss := range sr.Issues {
			comics[iss.ID] = true
			resp.ProgressIDs = append(resp.ProgressIDs, iss.ID) // see guest.go
		}
		if one := resp.PublisherNames[sr.Publisher]; one != "" {
			publishers[sr.Publisher] = one
		}
	}
	resp.PublisherNames = publishers
	resp.Queues, resp.QueueIDs = []QueueResponse{}, []string{}
	resp.Arcs, resp.ArcIDs = []ArcResponse{}, []string{} // they run through other series
	resp.SeriesReading, resp.Ratings = nil, nil          // how the owner reads
	if m := resp.Moved; m != nil {
		for was, now := range m.Comics {
			if !comics[now] {
				delete(m.Comics, was)
			}
		}
		for was, now := range m.Series {
			if !l.shows(now) {
				delete(m.Series, was)
			}
		}
	}
}

// lentStatus is all a visitor's device needs to know of a scan.
func lentStatus(now admin.ScanSnapshot) admin.ScanSnapshot {
	return admin.ScanSnapshot{
		IsScanning: now.IsScanning, LastScanAt: now.LastScanAt,
		LogEntries: []admin.ScanLogEntry{}, LockedEPUBs: []string{}, UnreadableComics: []admin.UnreadableComic{},
		UnreadableFolders: []string{}, SkippedFolders: []admin.SkippedFolder{}, CloudFolders: []admin.CloudFolder{},
		Notices: []store.Notice{},
	}
}

// lending is one guest code as its owner sees it. The code itself is told once,
// when it is made.
type lending struct {
	ID           string `json:"id"`
	CollectionID int    `json:"collection_id"`
	Collection   string `json:"collection"`
	EndsAt       string `json:"ends_at"`
	// Used says that a device has it now. Until then it has to be used by UseBy.
	Used   bool   `json:"used"`
	UseBy  string `json:"use_by,omitempty"`
	Device string `json:"device,omitempty"`
}

// HandleLend makes a guest code for a collection: {"collection_id": 5}. With
// "url", the address the visitor's device will use, it is also drawn for
// SpinRack to scan.
func (s *Server) HandleLend(w http.ResponseWriter, r *http.Request) {
	if !s.mayManageKeys(w, r) {
		return
	}
	var req struct {
		CollectionID int    `json:"collection_id"`
		URL          string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Choose a collection to lend.")
		return
	}
	address := ""
	if req.URL != "" {
		var err error
		if address, err = typedAddress(req.URL); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	c, err := s.Store.GetCollection(req.CollectionID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "That collection isn't there any more.")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	key, e, err := s.deviceKeys.addLent(c)
	if errors.Is(err, errTooManyKeys) {
		writeJSONError(w, http.StatusConflict, "There are too many devices. Remove one first.")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	log.Print("devices: a guest code was made, for one collection")
	out := struct {
		lending
		Key     string `json:"key"`
		Address string `json:"address,omitempty"`
		SVG     string `json:"svg,omitempty"`
	}{lending: lendingOf(e, c.Name, ""), Key: key, Address: address}
	if address != "" {
		if out.SVG, err = drawCode("lcs://connect?" + url.Values{"url": {address}, "password": {key}}.Encode()); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

func lendingOf(e deviceKeyEntry, collection, device string) lending {
	l := lending{ID: e.ID, CollectionID: e.Lent.Collection, Collection: collection,
		EndsAt: e.Lent.Until.UTC().Format(time.RFC3339), Used: e.Used != nil, Device: device}
	if !l.Used {
		l.UseBy = e.Made.Add(keyWaits).UTC().Format(time.RFC3339)
	}
	return l
}

// HandleLendings lists the guest codes that work, the one that ends last first.
func (s *Server) HandleLendings(w http.ResponseWriter, r *http.Request) {
	if !s.mayManageKeys(w, r) {
		return
	}
	names := map[string]string{}
	seen, err := s.Store.ListSeenDevices()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	for _, d := range seen {
		names[d.ID] = d.Name
	}
	out := []lending{}
	for _, e := range slices.Backward(s.deviceKeys.lent()) {
		set, err := s.lentSet(e.Lent)
		if errors.Is(err, sql.ErrNoRows) {
			continue // it opens nothing, unless the collection is put back
		}
		if err != nil {
			writeInternalError(w, err)
			return
		}
		out = append(out, lendingOf(e, set.collection.Name, names[e.Device]))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"lendings": out})
}

// guestsOf is the collection that each guest code opens, by the code's id.
func (s *Server) guestsOf() (map[string]string, error) {
	out := map[string]string{}
	if s.deviceKeys == nil {
		return out, nil
	}
	for _, e := range s.deviceKeys.lent() {
		c, err := s.Store.GetCollection(e.Lent.Collection)
		if err == nil {
			out[e.ID] = c.Name
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return out, nil
}

// HandleEndLending ends a guest code early.
func (s *Server) HandleEndLending(w http.ResponseWriter, r *http.Request) {
	if !s.mayManageKeys(w, r) {
		return
	}
	id := r.PathValue("id")
	if !slices.ContainsFunc(s.deviceKeys.lent(), func(e deviceKeyEntry) bool { return e.ID == id }) {
		writeJSONError(w, http.StatusNotFound, "That guest code has ended already.")
		return
	}
	s.HandleRemoveDeviceKey(w, r)
}

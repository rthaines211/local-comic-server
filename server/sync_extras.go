package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// What keeps several devices in step and an app has to know about. GET /sync
// sends each only to one that names it in with=, so the others get what they
// always got:
//
//	moved      the comics and series that have another id now, under the old one
//	bookmarks  all the bookmarks of each comic where one was added or removed
//	reading    the direction and stars given to series, and the stars of comics
//	lists      the collections and smart lists, when lists= isn't their digest
//	restore    went_back in place of everything, when the library was put back
//	           from an older copy than what the app has. The app then sends what
//	           it has (places with their read_at, bookmarks, queues), and asks
//	           again with since=0.

type SyncMoved struct {
	Comics map[string]string `json:"comics"`
	Series map[string]string `json:"series"`
}

type SyncBookmark struct {
	PageNum int    `json:"page_num"`
	Note    string `json:"note"`
	At      int64  `json:"at"` // when it was added or noted, unix ms
}

type SyncLists struct {
	Digest      string               `json:"digest"`
	Collections []CollectionResponse `json:"collections"`
	SmartLists  []SyncSmartList      `json:"smart_lists"`
}

// SyncSmartList has the rules, and which series they come to now.
type SyncSmartList struct {
	ID         int             `json:"id"`
	Name       string          `json:"name"`
	Icon       string          `json:"icon"`
	Color      string          `json:"color"`
	Position   int             `json:"position"`
	Conditions json.RawMessage `json:"conditions"`
	Match      string          `json:"match"` // "all" or "any"
	SeriesIDs  []string        `json:"series_ids"`
}

func (s *Server) syncExtras(resp *SyncResponse, r *http.Request, with []string, sinceMs int64) error {
	// A second more, for what was written while the sync before was made.
	since := max(sinceMs-1000, 0)
	if slices.Contains(with, "moved") {
		comics, series, err := s.Store.MovedSince(since)
		if err != nil {
			return err
		}
		if len(comics)+len(series) > 0 {
			resp.Moved = &SyncMoved{comics, series}
		}
	}
	if slices.Contains(with, "bookmarks") && !isGuest(r) { // they are the owner's
		changed, err := s.Store.BookmarksSince(since)
		if err != nil {
			return err
		}
		resp.Bookmarks = make(map[string][]SyncBookmark, len(changed))
		for id, list := range changed {
			out := make([]SyncBookmark, len(list))
			for i, b := range list {
				out[i] = SyncBookmark{b.PageNum, b.Note, b.CreatedAt.UnixMilli()}
			}
			resp.Bookmarks[id] = out
		}
	}
	if slices.Contains(with, "reading") && !isGuest(r) { // the owner's too
		since := since
		// An app that asks for this for the first time has the rest already.
		if n, err := strconv.ParseInt(r.URL.Query().Get("reading_since"), 10, 64); err == nil && n >= 0 {
			since = n
		}
		var err error
		if resp.SeriesReading, err = s.Store.SeriesReadersSince(since); err != nil {
			return err
		}
		if resp.Ratings, err = s.Store.RatingsSince(since); err != nil {
			return err
		}
	}
	if slices.Contains(with, "lists") {
		lists, err := s.syncLists(lentTo(r))
		if err != nil {
			return err
		}
		if lists.Digest != r.URL.Query().Get("lists") {
			resp.Lists = lists
		}
	}
	return nil
}

func (s *Server) syncLists(l *lentSet) (*SyncLists, error) {
	out := &SyncLists{SmartLists: []SyncSmartList{}}
	var err error
	if out.Collections, err = s.collectionResponses(l); err != nil {
		return nil, err
	}
	var filters []store.SmartFilter
	if l == nil { // their rules name others' series
		filters, err = s.Store.ListSmartFilters()
	}
	if err != nil {
		return nil, err
	}
	series, err := s.smartListSeries(filters)
	if err != nil {
		return nil, err
	}
	for _, f := range filters {
		rules := json.RawMessage(f.Conditions)
		if !json.Valid(rules) {
			rules = json.RawMessage("[]")
		}
		out.SmartLists = append(out.SmartLists, SyncSmartList{f.ID, f.Name, f.Icon, f.Color, f.Position, rules, f.Match, series[f.ID]})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	out.Digest = hex.EncodeToString(sum[:16])
	return out, nil
}

func (s *Server) sendWentBack(w http.ResponseWriter) {
	id, err := s.Store.ServerID()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"server_id": id, "went_back": true})
}

// giveSyncTime notes that a server_time is given out. During a scan the library
// file can be taken for seconds, and a sync doesn't wait for that: a time that
// isn't noted costs a device one full sync, and only if LCS is stopped right then.
func (s *Server) giveSyncTime(at int64) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Store.GiveSyncTime(at); err != nil {
			log.Printf("sync: %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(250 * time.Millisecond):
	}
}

// noteSentLists keeps what this sync tells the device about queues and reading
// orders, to understand what it sends back: see store/list_merge.go.
func (s *Server) noteSentLists(r *http.Request, sinceMs int64, resp *SyncResponse) {
	sent := store.SentLists{Device: appDevice(r), Since: sinceMs, At: resp.ServerTime,
		Queues: map[string]store.ListState{}, Orders: map[string]store.ListState{}}
	for _, q := range resp.Queues {
		sent.Queues[q.ID] = store.ListState{Name: q.Name, Icon: q.Icon, Color: q.Color, Position: q.Position, Items: q.SeriesIDs}
	}
	for _, a := range resp.Arcs {
		if a.Source == "user" {
			sent.Orders[a.ID] = store.ListState{Name: a.Name, Position: a.Position, Items: a.IssueIDs}
		}
	}
	if err := s.Store.NoteSentLists(sent); err != nil {
		log.Printf("sync: noting the lists sent: %v", err)
	}
}

// appDevice is the id SpinRack gives with each request; "" for anything else.
func appDevice(r *http.Request) string {
	id := r.Header.Get("X-Device-ID")
	return id[:min(len(id), 128)]
}

// clockOff is how many ms the device's clock is behind ours, by the time it says
// it sent this at (X-Device-Time, unix ms; SpinRack from 1.4 on). What it says
// happened at some time was that much later. A little is only the way here.
func clockOff(r *http.Request) int64 {
	sent, err := strconv.ParseInt(r.Header.Get("X-Device-Time"), 10, 64)
	if err != nil || sent <= 0 {
		return 0
	}
	off := time.Now().UnixMilli() - sent
	if off > -10_000 && off < 10_000 {
		return 0
	}
	return off
}

func atOurTime(at *int64, off int64) *int64 {
	if at == nil || off == 0 {
		return at
	}
	t := max(*at+off, 0)
	return &t
}

// HandleChangeBookmarks takes bookmarks that were added, noted or removed. Of two
// changes to one the later counts, so they can be sent again and in any order.
func (s *Server) HandleChangeBookmarks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []struct {
			ComicID string `json:"comic_id"`
			PageNum int    `json:"page_num"`
			Note    string `json:"note"`
			At      int64  `json:"at"` // unix ms; 0 = now
			Gone    bool   `json:"gone"`
		} `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	off := clockOff(r)
	list := make([]store.BookmarkChange, len(req.Items))
	for i, it := range req.Items {
		if it.ComicID == "" || it.PageNum < 0 {
			writeJSONError(w, http.StatusBadRequest, "item "+strconv.Itoa(i+1)+" needs a comic_id and a page_num")
			return
		}
		list[i] = store.BookmarkChange{ComicID: it.ComicID, PageNum: it.PageNum, Note: it.Note, Gone: it.Gone, At: it.At}
		if it.At > 0 {
			list[i].At = it.At + off
		}
	}
	if err := s.Store.ChangeBookmarks(appDevice(r), list); err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

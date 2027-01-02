package server

import (
	"cmp"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// readingFor is how long after its last page turn a device still counts as
// reading.
const readingFor = 5 * time.Minute

// noteDeviceReading keeps what a device reads, for GET /now. It hangs on the
// progress a device saves, not on the pages it is sent: those are fetched
// ahead, and are also sent for a comic read in private reading, which saves
// none.
func (s *Server) noteDeviceReading(r *http.Request, comicID string, req PutReadingRequest) {
	id := r.Header.Get("X-Device-ID")
	if id == "" || req.TotalPages <= 0 {
		return
	}
	at := time.Now()
	if req.ReadAt != nil { // saved up while the server was out of reach
		if t := time.UnixMilli(*req.ReadAt); t.Before(at) {
			at = t
		}
	}
	err := s.Store.NoteDeviceReading(store.DeviceReading{
		DeviceID: id[:min(len(id), 128)], ComicID: comicID,
		Page: req.CurrentPage, Total: req.TotalPages, At: at,
	})
	if err != nil {
		log.Printf("now: %v", err) // the page itself is saved
	}
}

// NowReading is a comic on a device.
type NowReading struct {
	ComicID string `json:"comic_id"`
	Title   string `json:"title"`
	Page    int    `json:"page"` // counted from 1
	Total   int    `json:"total"`
	// Reading is false once it is finished or put away.
	Reading bool      `json:"reading"`
	At      time.Time `json:"at"`
}

// NowDevice is a client and what it read last.
type NowDevice struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	UserAgent string      `json:"user_agent"`
	LastSeen  time.Time   `json:"last_seen"`
	Read      *NowReading `json:"read"`
}

type NowFolder struct {
	Path   string `json:"path"`
	Series int    `json:"series"`
}

type NowSeries struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type NowResponse struct {
	Devices []NowDevice `json:"devices"`
	Series  int         `json:"series"`
	Folders []NowFolder `json:"folders"`
	// JustIn are the newest series, at most nowJustIn.
	JustIn []NowSeries `json:"just_in"`
	// Pages read on each of the last seven days, today last.
	Pages  []store.DailyPages `json:"pages"`
	Review int                `json:"review"`
	// Busy is why LCS shouldn't be restarted right now: "reading" when a device is
	// being read on, "scanning", or "". A comic in this Mac's own window doesn't
	// count: who looks at it is the one who would restart LCS.
	Busy string `json:"busy"`
}

// pagesFor is how long after its last page a device is likely still reading. A
// reader fetches the next pages with each one it turns.
const pagesFor = 3 * time.Minute

func (s *Server) busy(now time.Time) string {
	if last := s.lastPageAway.Load(); last != 0 && now.Sub(time.Unix(0, last)) < pagesFor {
		return "reading"
	}
	if s.scanning() {
		return "scanning"
	}
	return ""
}

const nowJustIn = 5

// HandleNow tells LCS's menu bar panel everything it shows, in one answer.
func (s *Server) HandleNow(w http.ResponseWriter, r *http.Request) {
	out, err := s.now(time.Now())
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

func (s *Server) now(now time.Time) (*NowResponse, error) {
	seen, err := s.Store.ListSeenDevices()
	if err != nil {
		return nil, err
	}
	read, err := s.Store.ListDeviceReading()
	if err != nil {
		return nil, err
	}
	series, err := s.Store.ListShownSeries()
	if err != nil {
		return nil, err
	}
	pages, err := s.Store.PagesByDay(now, 7)
	if err != nil {
		return nil, err
	}
	out := &NowResponse{Devices: []NowDevice{}, Series: len(series), Folders: []NowFolder{}, JustIn: []NowSeries{}, Pages: pages}
	out.Busy = s.busy(now)
	if s.Admin != nil {
		out.Review = s.Admin.InboxCount()
	}

	last := map[string]*NowReading{}
	for _, d := range read {
		title, ok := s.comicTitle(d.ComicID)
		if !ok {
			continue // not in the library any more
		}
		last[d.DeviceID] = &NowReading{
			ComicID: d.ComicID, Title: title, Page: min(d.Page+1, d.Total), Total: d.Total,
			Reading: d.Page < d.Total && now.Sub(d.At) < readingFor, At: d.At,
		}
	}
	for _, d := range seen {
		out.Devices = append(out.Devices, NowDevice{ID: d.ID, Name: d.Name, UserAgent: d.UserAgent, LastSeen: d.LastSeen, Read: last[d.ID]})
	}

	// The same rule as the LCS window's Folders card.
	for _, dir := range s.chosenDirs() {
		f := NowFolder{Path: dir}
		for _, sr := range series {
			if p := store.DiskFolder(sr.FolderPath); p == dir || strings.HasPrefix(filepath.ToSlash(p), strings.TrimSuffix(filepath.ToSlash(dir), "/")+"/") {
				f.Series++
			}
		}
		out.Folders = append(out.Folders, f)
	}

	// Like the window's Just in: a series from before the server kept the date
	// it was added (1970) isn't new.
	fresh := slices.DeleteFunc(slices.Clone(series), func(sr store.Series) bool { return sr.CreatedAt.Year() <= 2000 })
	slices.SortStableFunc(fresh, func(a, b store.Series) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	for _, sr := range fresh[:min(len(fresh), nowJustIn)] {
		out.JustIn = append(out.JustIn, NowSeries{ID: sr.ID, Name: sr.Name})
	}
	return out, nil
}

// comicTitle names a comic as a person would, "Saga #12".
func (s *Server) comicTitle(id string) (string, bool) {
	iss, err := s.Store.GetIssue(id)
	if err != nil {
		return "", false
	}
	sr, err := s.Store.GetSeries(iss.SeriesID)
	if err != nil {
		return "", false
	}
	return opdsIssueTitle(*sr, *iss), true
}

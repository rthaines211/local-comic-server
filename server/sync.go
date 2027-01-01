package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/comicvine"
	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// SyncSeriesResponse is a library series with its issues inline, as returned
// by GET /sync. It intentionally has no read_count: the client computes read
// counts from its own mirrored progress.
type SyncSeriesResponse struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	FolderPath       string          `json:"folder_path"`
	IssueCount       int             `json:"issue_count"`
	CoverURL         string          `json:"cover_url"`
	OwnCover         bool            `json:"own_cover,omitempty"` // a picture someone gave it
	Writer           string          `json:"writer"`
	Penciller        string          `json:"penciller"`
	Publisher        string          `json:"publisher"`
	Genres           []string        `json:"genres"`
	Year             int             `json:"year"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
	Description      string          `json:"description,omitempty"`
	StartYear        int             `json:"start_year,omitempty"`
	Creators         []store.Creator `json:"creators,omitempty"`
	EnrichmentStatus string          `json:"enrichment_status,omitempty"`
	Issues           []IssueResponse `json:"issues"`
	annualFields
}

type SyncResponse struct {
	ServerID    string                    `json:"server_id"` // see Store.ServerID
	ServerTime  int64                     `json:"server_time"`
	Series      []SyncSeriesResponse      `json:"series"`
	Progress    []ReadingProgressResponse `json:"progress"`
	SeriesIDs   []string                  `json:"series_ids,omitzero"`
	ProgressIDs []string                  `json:"progress_ids,omitzero"`
	Queues      []QueueResponse           `json:"queues"`
	QueueIDs    []string                  `json:"queue_ids,omitzero"`
	Arcs        []ArcResponse             `json:"arcs"`
	ArcIDs      []string                  `json:"arc_ids,omitzero"`
	// PublisherNames are the publishers of the series here that have a more
	// usual spelling: {"VIZ Media": "Viz"}. The series keep the name they had,
	// because SpinRack before 1.3 locks by it; a newer one shows the other. All
	// of them every time, so it doesn't matter which was updated first.
	PublisherNames map[string]string `json:"publisher_names"`

	// Only for who asks for them: see syncExtras.
	Moved     *SyncMoved                `json:"moved,omitempty"`
	Bookmarks map[string][]SyncBookmark `json:"bookmarks,omitzero"`
	Lists     *SyncLists                `json:"lists,omitempty"`

	SeriesReading []store.SeriesReader `json:"series_reading,omitzero"`
	Ratings       []store.Rating       `json:"ratings,omitzero"`

	// In place of the four lists of ids, for who asks with ids=digest.
	Digests *SyncDigests `json:"id_digests,omitempty"`
}

// SyncDigests says which series, places, queues and arcs there are without
// naming them: see idDigest. A client that has the same after it took in the
// changes has nothing to remove. One that hasn't asks again without ids=digest.
type SyncDigests struct {
	Series   string `json:"series"`
	Progress string `json:"progress"`
	Queues   string `json:"queues"`
	Arcs     string `json:"arcs"`
}

// idDigest is the start of the SHA-256 of the ids, sorted by their bytes, with a
// line feed after each. SpinRack does the same.
func idDigest(ids []string) string {
	h := sha256.New()
	for _, id := range slices.Sorted(slices.Values(ids)) {
		io.WriteString(h, id+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// ArcResponse is a story arc with its member issue ids, as returned by
// GET /sync.
type ArcResponse struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	ImageURL      string   `json:"image_url"`
	SelfContained *bool    `json:"self_contained"`
	Total         int      `json:"total"`
	IssueIDs      []string `json:"issue_ids"`
	Source        string   `json:"source"`
	Publisher     string   `json:"publisher"`
	StartYear     int      `json:"start_year"`
	EndYear       int      `json:"end_year"`
	Description   string   `json:"description"`
	Position      int      `json:"position,omitempty"` // of a user-made one
}

// HandleSync returns all series/progress changed since the given watermark
// (unix milliseconds), plus full ID lists so the client can prune deletions.
// An app that finds no list deletes everything, so they only stay out for one
// that asks for their digests (ids=digest): with thousands of finished comics
// they are nearly all of a sync in which nothing changed.
func (s *Server) HandleSync(w http.ResponseWriter, r *http.Request) {
	sinceMs, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	if err != nil || sinceMs < 0 {
		sinceMs = 0
	}
	serverTime := time.Now().UnixMilli()
	with := strings.Split(r.URL.Query().Get("with"), ",")
	// The library went back to a copy after this device synced. LCS did that
	// itself (CameBackAt), or found it out from the time the device has.
	restored, itsPlaces, err := s.Store.CameBackAt()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	known := sinceMs > 0 && !restored.IsZero() && sinceMs <= restored.UnixMilli()
	back := known
	if !known {
		if back, err = s.Store.WentBack(sinceMs, serverTime); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	if back && !(known && itsPlaces) && !isGuest(r) && slices.Contains(with, "restore") {
		s.sendWentBack(w)
		return
	}
	if known {
		// What the device has may be newer than what is true here now.
		sinceMs = 0
	}
	since := sinceMs / 1000
	if since > 0 {
		// 1s overlap: updated_at has second resolution, so a write in the same
		// second as the previous server_time would otherwise be missed. Client
		// upserts are idempotent, so re-sending is harmless.
		since--
	}
	seriesSince := since
	if back {
		// An app that can't send what it has gets the comics again. What was
		// read or put in a list since that copy is only there, so that stays.
		seriesSince = 0
	}
	lent := lentTo(r)
	if lent != nil {
		seriesSince = 0 // see lentSync
	}
	s.giveSyncTime(serverTime)

	changed, err := s.Store.ListShownSeriesUpdatedSince(seriesSince)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	changed = lent.only(changed)
	extras := s.enrichmentExtras()
	seriesIDsForGenres := make([]string, len(changed))
	for i := range changed {
		seriesIDsForGenres[i] = changed[i].ID
	}
	genresBySeries, err := s.Store.ListGenresForSeries(seriesIDsForGenres)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	annualLinks, err := s.Store.ListAnnualLinks()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	ownCovers, err := s.Store.SeriesWithOwnCover()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	seriesOut := make([]SyncSeriesResponse, 0, len(changed))
	for i := range changed {
		series := &changed[i]
		genres := genresBySeries[series.ID]
		if genres == nil {
			genres = []string{}
		}
		coverURL := ""
		if series.CoverPath != "" {
			coverURL = "/library/" + series.ID + "/cover"
		}
		resp := SyncSeriesResponse{
			ID:         series.ID,
			Name:       series.Name,
			FolderPath: store.DiskFolder(series.FolderPath),
			IssueCount: series.IssueCount,
			CoverURL:   coverURL,
			OwnCover:   ownCovers[series.ID] > 0,
			Writer:     series.Writer,
			Penciller:  series.Penciller,
			Publisher:  series.Publisher,
			Genres:     genres,
			Year:       series.Year,
			CreatedAt:  series.CreatedAt.UTC().Format(time.RFC3339),
			UpdatedAt:  series.UpdatedAt.UTC().Format(time.RFC3339),
			Issues:     s.issuesFor(r, series),

			Description:  comicvine.StripHTML(series.Description),
			annualFields: s.annualFieldsFor(series, annualLinks),
		}
		if e, ok := extras[series.ID]; ok {
			resp.StartYear = e.StartYear
			resp.Creators = e.Creators
			resp.EnrichmentStatus = e.Status
			if e.Publisher != "" {
				resp.Publisher = e.Publisher
			}
			if e.Writer != "" {
				resp.Writer = e.Writer
			}
			if e.Penciller != "" {
				resp.Penciller = e.Penciller
			}
			if e.StartYear > 0 {
				resp.Year = e.StartYear
			}
		}
		seriesOut = append(seriesOut, resp)
	}

	progress, err := s.Store.ListProgressUpdatedSince(since)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	progressComicIDs := make([]string, len(progress))
	for i, p := range progress {
		progressComicIDs[i] = p.ComicID
	}
	chaptersByComic, err := s.Store.ListChaptersForComics(progressComicIDs)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	progressOut := make([]ReadingProgressResponse, 0, len(progress))
	for _, p := range progress {
		chapters := chaptersByComic[p.ComicID]
		progressOut = append(progressOut, ReadingProgressResponse{
			ComicID:     p.ComicID,
			CurrentPage: p.CurrentPage,
			TotalPages:  p.TotalPages,
			UpdatedAt:   p.UpdatedAt.UTC().Format(time.RFC3339),
			Chapters:    chapters,
		})
	}

	seriesIDs, err := s.Store.ListShownSeriesIDs()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	progressIDs, err := s.Store.ListProgressComicIDs()
	if isGuest(r) {
		progressOut = progressOut[:0]
		progressIDs, err = s.Store.ListIssueIDs() // see guest.go
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}

	changedQueues, err := s.Store.ListQueuesUpdatedSince(since)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	queuesOut, err := s.buildQueueResponses(changedQueues)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	queueIDs, err := s.Store.ListQueueIDs()
	if err != nil {
		writeInternalError(w, err)
		return
	}

	changedArcs, err := s.Store.ListArcsUpdatedSince(seriesSince)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	changedArcs = slices.DeleteFunc(changedArcs, func(a store.Arc) bool {
		return a.Source == "user" && a.UpdatedAt.Unix() <= since
	})
	arcIDsForIssues := make([]string, len(changedArcs))
	for i, a := range changedArcs {
		arcIDsForIssues[i] = a.ID
	}
	issueIDsByArc, err := s.Store.ListIssueIDsForArcs(arcIDsForIssues)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	arcsOut := make([]ArcResponse, 0, len(changedArcs))
	for _, a := range changedArcs {
		issueIDs := issueIDsByArc[a.ID]
		if issueIDs == nil {
			issueIDs = []string{}
		}
		arcsOut = append(arcsOut, ArcResponse{
			ID: a.ID, Name: a.Name, ImageURL: a.ImageURL,
			SelfContained: a.SelfContained, Total: a.TotalIssues, IssueIDs: issueIDs,
			Source: a.Source, Publisher: a.Publisher, StartYear: a.StartYear, EndYear: a.EndYear,
			Description: a.Description, Position: a.Position,
		})
	}
	arcIDs, err := s.Store.ListArcIDs()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if arcIDs == nil {
		arcIDs = []string{}
	}

	serverID, err := s.Store.ServerID()
	if err != nil {
		writeInternalError(w, err)
		return
	}

	names, err := s.Store.ShownPublishers()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	publisherNames := map[string]string{}
	for _, name := range names {
		name = metadata.CanonicalPublisher(name)
		if one := metadata.OnePublisher(name); one != name {
			publisherNames[name] = one
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	resp := SyncResponse{
		PublisherNames: publisherNames,

		ServerID:    serverID,
		ServerTime:  serverTime,
		Series:      seriesOut,
		Progress:    progressOut,
		SeriesIDs:   seriesIDs,
		ProgressIDs: progressIDs,
		Queues:      queuesOut,
		QueueIDs:    queueIDs,
		Arcs:        arcsOut,
		ArcIDs:      arcIDs,
	}
	if err := s.syncExtras(&resp, r, with, sinceMs); err != nil {
		writeInternalError(w, err)
		return
	}
	lentSync(&resp, lent)
	if r.URL.Query().Get("ids") == "digest" {
		resp.Digests = &SyncDigests{idDigest(resp.SeriesIDs), idDigest(resp.ProgressIDs), idDigest(resp.QueueIDs), idDigest(resp.ArcIDs)}
		resp.SeriesIDs, resp.ProgressIDs, resp.QueueIDs, resp.ArcIDs = nil, nil, nil, nil
	}
	if !isGuest(r) { // whose changes are refused
		s.noteSentLists(r, sinceMs, &resp)
	}
	json.NewEncoder(w).Encode(resp)
}

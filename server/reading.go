package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

type ReadingProgressResponse struct {
	ComicID     string          `json:"comic_id"`
	CurrentPage int             `json:"current_page"`
	TotalPages  int             `json:"total_pages"`
	UpdatedAt   string          `json:"updated_at"`
	SeriesID    string          `json:"series_id,omitempty"`
	Chapters    []store.Chapter `json:"chapters,omitempty"`
}

type ReadingListResponse struct {
	InProgress []ReadingProgressResponse `json:"in_progress"`
}

type PutReadingRequest struct {
	CurrentPage int `json:"current_page"`
	TotalPages  int `json:"total_pages"`
	// The app also sends its own "id" (a string); decoding that into
	// store.Bookmark failed the whole PUT.
	Bookmarks []struct {
		PageNum   int    `json:"page_num"`
		Note      string `json:"note"`
		CreatedAt string `json:"created_at"`
	} `json:"bookmarks,omitempty"`
	// Pointer so we can tell "field omitted" (nil → leave chapters untouched)
	// from "field present, empty" ([] → clear all). A routine progress save
	// omits chapters; only an explicit chapter write replaces the set.
	Chapters *[]store.Chapter `json:"chapters"`
	// Optional client content-time (unix ms). Stale writes (≤ stored) get 409.
	ReadAt *int64 `json:"read_at"`
}

func (s *Server) HandleGetReading(w http.ResponseWriter, r *http.Request) {
	inProgress, err := s.Store.ListInProgress()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if isGuest(r) {
		inProgress = nil
	}

	result := make([]ReadingProgressResponse, 0, len(inProgress))
	for _, p := range inProgress {
		resp := ReadingProgressResponse{
			ComicID:     p.ComicID,
			CurrentPage: p.CurrentPage,
			TotalPages:  p.TotalPages,
			UpdatedAt:   p.UpdatedAt.Format("2006-01-02T15:04:05Z"),
		}
		// The issue row knows its series; a folder-name match would miss
		// issues in a twin folder (ScanLibrary).
		if id, err := s.Store.SeriesIDForComic(p.ComicID); err == nil {
			resp.SeriesID = id
		}
		result = append(result, resp)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(ReadingListResponse{InProgress: result})
}

type BatchReadingItem struct {
	ComicID     string `json:"comic_id"`
	CurrentPage int    `json:"current_page"`
	TotalPages  int    `json:"total_pages"`
	ReadAt      *int64 `json:"read_at"`
}

type BatchReadingRequest struct {
	Items []BatchReadingItem `json:"items"`
	// When the marks were made (unix ms), for items without their own. Send it
	// for marks made offline: one older than the stored place is skipped.
	// Without it they were made just now.
	ReadAt *int64 `json:"read_at"`
}

func (s *Server) HandleBatchReading(w http.ResponseWriter, r *http.Request) {
	var req BatchReadingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	off := clockOff(r)
	items := make([]store.Progress, len(req.Items))
	for i, item := range req.Items {
		items[i] = store.Progress{
			ComicID:     item.ComicID,
			CurrentPage: item.CurrentPage,
			TotalPages:  item.TotalPages,
			ReadAt:      atOurTime(cmp.Or(item.ReadAt, req.ReadAt), off),
		}
	}
	if err := s.Store.BatchUpsertProgress(items); errors.Is(err, store.ErrImpossiblePlace) {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	} else if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

type BatchDeleteReadingRequest struct {
	ComicIDs []string `json:"comic_ids"`
	ReadAt   *int64   `json:"read_at"` // as in BatchReadingRequest
}

// HandleBatchDeleteReading deletes progress records (mark-series-unread).
// Without read_at it always applies: a version of SpinRack from before it sent
// one can't say how old a mark is.
func (s *Server) HandleBatchDeleteReading(w http.ResponseWriter, r *http.Request) {
	var req BatchDeleteReadingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Store.BatchDeleteProgress(req.ComicIDs, atOurTime(req.ReadAt, clockOff(r))); err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// placeForChapters fills in the place of a request that has only chapters: the
// stored one, or the start of the comic. Devices get chapters along with a place.
func (s *Server) placeForChapters(id string, req *PutReadingRequest) {
	if p, err := s.Store.GetProgress(id); err == nil {
		req.CurrentPage, req.TotalPages = p.CurrentPage, p.TotalPages
		return
	}
	req.TotalPages = s.kosyncPageCount(id)
	for _, c := range *req.Chapters { // its drive may be away; opening it puts this right
		req.TotalPages = max(req.TotalPages, c.PageNum+1, 1)
	}
}

func (s *Server) HandlePutReading(w http.ResponseWriter, r *http.Request) {
	id := s.Store.CurrentComicID(r.PathValue("id"))
	var req PutReadingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	off := clockOff(r)
	req.ReadAt = atOurTime(req.ReadAt, off)
	asked := req
	bookmarks := make([]store.BookmarkChange, len(req.Bookmarks))
	for i, bm := range req.Bookmarks {
		bookmarks[i] = store.BookmarkChange{PageNum: bm.PageNum, Note: bm.Note}
		if at, err := time.Parse(time.RFC3339, bm.CreatedAt); err == nil {
			bookmarks[i].At = at.UnixMilli() + off
		}
	}
	if req.Chapters != nil && req.CurrentPage == 0 && req.TotalPages == 0 {
		// SpinRack found chapters in a comic nobody opened on that device.
		s.placeForChapters(id, &req)
	}
	if err := s.Store.UpsertProgress(store.Progress{
		ComicID: id, CurrentPage: req.CurrentPage, TotalPages: req.TotalPages, ReadAt: req.ReadAt,
	}); err != nil {
		if errors.Is(err, store.ErrStaleWrite) {
			// The place is old, and the bookmarks can still be news.
			if err := s.Store.TakeBookmarks(appDevice(r), id, bookmarks, true); err != nil {
				writeInternalError(w, err)
				return
			}
			writeJSONError(w, http.StatusConflict, "stale progress write")
			return
		}
		if errors.Is(err, store.ErrImpossiblePlace) {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeInternalError(w, err)
		return
	}
	s.noteDeviceReading(r, id, asked)
	if err := s.Store.TakeBookmarks(appDevice(r), id, bookmarks, false); err != nil {
		writeInternalError(w, err)
		return
	}
	// Only replace chapters when the client explicitly sent the field. A
	// chapters-less progress save (page turn) must not wipe the chapter set.
	if req.Chapters != nil {
		if err := s.Store.ReplaceChapters(id, *req.Chapters); err != nil {
			writeInternalError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

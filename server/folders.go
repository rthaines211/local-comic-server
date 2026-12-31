package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// The Mac app tells the server of another list of comics folders with
// PUT /library/folders, so that a comic someone is reading or downloading goes on.
// Before, only a restart could do it.

// FolderChange is the whole list, as the app would pass it at a start.
type FolderChange struct {
	Bookmarks []string `json:"bookmarks"` // the files that hold them, as after -bookmark
	Offline   []string `json:"offline"`   // paths, as after -offline
	// Moved are the folders that are somewhere else now.
	Moved []struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"moved"`
}

// ErrFoldersChanged ends a scan because the comics folders change. Another
// begins right after.
var ErrFoldersChanged = errors.New("scanner: the comics folders change")

// ErrFoldersBusy says that something is using the folders, so they can't change now.
var ErrFoldersBusy = errors.New("the comics folders are in use")

// foldersChanging asks the scan that is going on to stop: it goes by the folders
// it began with, from the first look to what it takes out at the end.
var foldersChanging atomic.Bool

// foldersWait is how long a change waits for that; a var for tests. A scan can be
// stuck on a drive that doesn't answer.
var foldersWait = 8 * time.Second

// BetweenScans runs change while no scan does. scans is what every scan holds.
// stopped says that one was going on, which then has to begin again.
func BetweenScans(scans *sync.Mutex, change func() error) (stopped bool, err error) {
	foldersChanging.Store(true)
	defer foldersChanging.Store(false)
	for end := time.Now().Add(foldersWait); !scans.TryLock(); time.Sleep(20 * time.Millisecond) {
		if stopped = true; time.Now().After(end) {
			return true, ErrFoldersBusy
		}
	}
	defer scans.Unlock()
	return stopped, change()
}

// HandleFolders takes the list from the app that started this server, and from
// nobody else: with the password alone, a device can't have other folders of the
// Mac shared. 204 once they are served; after 503 or 404 the app restarts the
// server, which always works.
func (s *Server) HandleFolders(w http.ResponseWriter, r *http.Request) {
	if s.UseFolders == nil || s.AppKey == "" {
		writeJSONError(w, http.StatusNotFound, "this LCS wasn't started by the Mac app")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-LCS-App-Key")), []byte(s.AppKey)) != 1 {
		writeJSONError(w, http.StatusForbidden, "only the Mac app that started LCS can do that")
		return
	}
	var change FolderChange
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&change); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.UseFolders(change); err != nil {
		log.Printf("comics folders: not changed: %v", err)
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

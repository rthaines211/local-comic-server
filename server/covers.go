package server

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/rthaines211/gutter-server/store"
)

// A shelf asks for all its covers at once. Only a few are made at a time, for
// each library folder on its own, so that a drive that hangs holds up its own
// covers only.
const coversAtOnce = 4

var coverSlots sync.Map // library folder -> chan struct{}

func coverSlot(absPath string) chan struct{} {
	root, _ := store.RootOf(absPath)
	slots, _ := coverSlots.LoadOrStore(root, make(chan struct{}, coversAtOnce))
	return slots.(chan struct{})
}

// serveSavedCover sends the cover saved as name, if there is one.
func (s *Server) serveSavedCover(w http.ResponseWriter, r *http.Request, name string) bool {
	if s.CoverDir == "" {
		return false
	}
	path := filepath.Join(s.CoverDir, name+".jpg")
	if _, err := os.Stat(path); err != nil {
		return false
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, path)
	return true
}

// serveNewCover makes a small cover from a comic's first page, saves it as name
// and sends it. A page that can't be made small is sent as it is.
func (s *Server) serveNewCover(w http.ResponseWriter, r *http.Request, name, absPath string) {
	slot := coverSlot(absPath)
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-r.Context().Done():
		return
	}
	if s.serveSavedCover(w, r, name) { // someone else asked for it too
		return
	}
	page, contentType, err := firstPage(absPath)
	if err != nil {
		s.writeNotOpened(w, absPath, err)
		return
	}
	data, err := thumbnail(bytes.NewReader(page))
	if err != nil {
		log.Printf("cover of %s: sending the whole page: %v", filepath.Base(absPath), err)
		data = page
	} else {
		contentType = "image/jpeg"
		if s.CoverDir != "" {
			if err := saveWhole(filepath.Join(s.CoverDir, name+".jpg"), data); err != nil {
				log.Printf("saving the cover of %s: %v", filepath.Base(absPath), err)
			}
		}
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(data)
}

// firstPage reads a comic's first page and leaves the comic closed, unless
// someone is reading it.
func firstPage(absPath string) (data []byte, contentType string, err error) {
	c, err := openComic(absPath, false)
	if err != nil {
		return nil, "", err
	}
	defer c.release()
	rc, contentType, err := c.pageAt(0)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	data, err = io.ReadAll(rc)
	return data, contentType, err
}

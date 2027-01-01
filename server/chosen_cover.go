package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"net/http"
	"path/filepath"
	"slices"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// A series' cover is its first comic's, or the picture in its folder. Someone can
// pick another of its comics instead. The pick is a comic's id with the series
// (store.Series.ChosenCover), so a scan leaves it alone; when that comic is gone,
// the usual cover is back.

// chosenStamp is the stamp of a cover from the comic id with this stamp of its own.
func chosenStamp(id, stamp string) string {
	h := fnv.New64a()
	h.Write([]byte(id))
	return fmt.Sprintf("chosen %x %s", h.Sum64(), stamp)
}

// pickedCover is coverOf, from the comic at pick when that isn't "". One that has no
// good page gives the usual cover, with a stamp of its own, so that it isn't tried
// again until it changes.
func pickedCover(sr *store.Series, pick string, paths []string) (coverPicture, error) {
	if pick == "" {
		return coverOf(sr, paths)
	}
	stamp := chosenStamp(sr.ChosenCover, comicStamp(pick))
	cover, err := comicCover(pick)
	if !cover.made {
		if !fileIsBad(pick, err) {
			return cover, err
		}
		log.Printf("cover of %s: not from %s, which was picked: %v", sr.Name, filepath.Base(pick), err)
		if cover, err = coverOf(sr, paths); !cover.made {
			return cover, err
		}
	}
	_, picture := splitNote(cover.data)
	cover.data = withNote(picture, coverNote(stamp))
	return cover, nil
}

// HandlePutSeriesCover handles PUT /library/{id}/cover: {"comic_id": "x"} gives the
// series the cover of comic x, one of those shown in it. The answer has the pick
// before, for Undo: {"was": ""} was the usual cover.
func (s *Server) HandlePutSeriesCover(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ComicID string `json:"comic_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ComicID == "" {
		writeJSONError(w, http.StatusBadRequest, "comic_id is needed")
		return
	}
	s.chooseCover(w, r.PathValue("id"), req.ComicID)
}

// HandleDeleteSeriesCover handles DELETE /library/{id}/cover: the usual cover again.
func (s *Server) HandleDeleteSeriesCover(w http.ResponseWriter, r *http.Request) {
	s.chooseCover(w, r.PathValue("id"), "")
}

func (s *Server) chooseCover(w http.ResponseWriter, id, comic string) {
	sr, err := s.Store.GetSeries(id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "series not found")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	pick := ""
	if comic != "" {
		shown, err := s.Store.ShownIssueIDs(id)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if !slices.Contains(shown, comic) {
			writeJSONError(w, http.StatusBadRequest, "that comic isn't in this series")
			return
		}
		if pick, err = s.resolveComicPath(comic); err != nil {
			s.writeNotFound(w, comic, err)
			return
		}
	}
	// The cover first: nothing changes when it can't be made.
	files, err := s.Store.ListIssues(id)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	var issues []store.IssueFile
	for _, i := range files {
		issues = append(issues, store.IssueFile{ID: i.ID, Filename: i.Filename, Root: i.Root})
	}
	paths := comicPaths(sr, issues)
	if len(paths) == 0 {
		writeJSONError(w, http.StatusNotFound, "no cover")
		return
	}
	of := paths[0]
	if pick != "" {
		of = pick
	}
	slot := coverSlot(of)
	slot <- struct{}{}
	defer func() { <-slot }()
	sr.ChosenCover = comic
	var cover coverPicture
	if pick != "" {
		if cover, err = comicCover(pick); !cover.made && fileIsBad(pick, err) {
			writeProblem(w, http.StatusUnprocessableEntity, orEmpty(whyNot(pick, err)), pick)
			return
		}
	}
	if pick == "" || cover.made {
		cover, err = pickedCover(sr, pick, paths)
	}
	if !cover.made {
		s.writeNotOpened(w, of, err)
		return
	}
	if s.CoverDir != "" {
		if err := saveWhole(filepath.Join(s.CoverDir, store.CoverFile("series", id)), cover.data); err != nil {
			s.writeNotOpened(w, of, err)
			return
		}
	}
	was, err := s.Store.SetChosenCover(id, comic)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if s.Covers != nil {
		s.Covers.Wake() // it may have been at this very cover
	}
	writeJSON(w, map[string]string{"was": was})
}

func orEmpty(code string) string {
	if code == "" {
		return archive.Empty
	}
	return code
}

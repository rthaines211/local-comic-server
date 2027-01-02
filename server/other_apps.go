package server

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rthaines211/gutter-server/incloud"
	"github.com/rthaines211/gutter-server/otherapps"
	"github.com/rthaines211/gutter-server/store"
)

// Read marks and places from YACReader and ComicRack. LCS gets the other app's file,
// says what it would bring, and brings it once that was seen. Nothing is written in
// that file, nor in any comic.

// importBytes is the most such a file can be; a var for tests. A ComicRack database
// has about 2 KB for a comic.
var importBytes int64 = 2 << 30

// placePlan is what was shown last, until it is brought in.
type placePlan struct {
	sync.Mutex
	id     string
	app    string
	places []store.OtherPlace
}

// ImportedPlace is a place in the answer.
type ImportedPlace struct {
	ComicID string `json:"comic_id"`
	Series  string `json:"series"`
	Number  string `json:"number"`
	File    string `json:"file"` // in LCS
	Read    bool   `json:"read"`
	Page    int    `json:"page"` // from 0
	Pages   int    `json:"pages"`
	At      int64  `json:"at,omitempty"` // unix ms, left out when the other app doesn't know
	// LCS's own place, left out when there is none.
	WasPage  *int `json:"was_page,omitempty"`
	WasPages int  `json:"was_pages,omitempty"`
}

// TheirComic is a comic of the other app that isn't brought in.
type TheirComic struct {
	File   string `json:"file"` // with its folders, as the other app has it
	Series string `json:"series,omitempty"`
	Number string `json:"number,omitempty"`
}

type importPreview struct {
	ID       string          `json:"id"`
	App      string          `json:"app"`
	All      int             `json:"comics"` // in the other app's library
	Marked   int             `json:"marked"` // those read or begun
	Bring    []ImportedPlace `json:"bring"`
	Newer    int             `json:"kept_newer"` // LCS's own place is newer
	Ahead    int             `json:"kept_ahead"` // as far or further
	Hidden   int             `json:"hidden"`     // of Bring's, in hidden series: counted, not named
	NotFound []TheirComic    `json:"not_found"`
	Unclear  []TheirComic    `json:"unclear"` // more than one comic in LCS could be it
}

// HandleImportPreview handles POST /imports/places with the other app's file as its
// body, or with ?folder= one of the comics folders, for a YACReader library in there.
// It changes nothing.
func (s *Server) HandleImportPreview(w http.ResponseWriter, r *http.Request) {
	var file string
	if folder := r.URL.Query().Get("folder"); folder != "" {
		if !slices.Contains(s.yacReaderFolders(), folder) {
			writeJSONError(w, http.StatusNotFound, "there is no YACReader library in this folder")
			return
		}
		file = filepath.Join(folder, yacReaderFile)
	}
	tmp, err := os.CreateTemp("", "lcs-import-*")
	if err != nil {
		writeInternalError(w, err)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	var from io.Reader
	if file != "" {
		f, err := os.Open(file)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		defer f.Close()
		from = io.LimitReader(f, importBytes)
	} else {
		// A large one over Wi-Fi takes longer than other requests get.
		c := http.NewResponseController(w)
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Minute))
		_ = c.SetWriteDeadline(time.Now().Add(15 * time.Minute))
		from = http.MaxBytesReader(w, r.Body, importBytes)
	}
	if _, err := io.Copy(tmp, from); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "This file is too large to be a comic app's library.")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "The file didn't arrive whole. Try again.")
		return
	}
	lib, err := otherapps.Read(tmp.Name())
	if err != nil {
		writeTheirProblem(w, err)
		return
	}
	p, places, err := s.planImport(lib)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	s.plan.Lock()
	s.plan.id, s.plan.app, s.plan.places = p.ID, lib.App, places
	s.plan.Unlock()
	writeJSON(w, p)
}

// writeTheirProblem answers with an otherapps.Problem's words.
func writeTheirProblem(w http.ResponseWriter, err error) {
	var p otherapps.Problem
	if errors.As(err, &p) {
		writeJSONError(w, http.StatusUnprocessableEntity, p.Error())
		return
	}
	writeInternalError(w, err)
}

func (s *Server) planImport(lib *otherapps.Library) (*importPreview, []store.OtherPlace, error) {
	ours, err := s.Store.ListOurs()
	if err != nil {
		return nil, nil, err
	}
	hidden, err := s.Store.HiddenComicIDs()
	if err != nil {
		return nil, nil, err
	}
	index := otherapps.NewIndex(ours)
	p := &importPreview{ID: rand.Text(), App: lib.App, All: lib.All, Marked: len(lib.Comics),
		Bring: []ImportedPlace{}, NotFound: []TheirComic{}, Unclear: []TheirComic{}}
	var found []otherapps.Ours
	var places []store.OtherPlace
	at := map[string]int{} // comic id to its place in both
	for _, c := range lib.Comics {
		o, is := index.Find(c, func(id string) bool { return s.startsWith(id, c.Hash) })
		theirs := TheirComic{c.Path, c.Series, c.Number}
		switch is {
		case otherapps.None:
			p.NotFound = append(p.NotFound, theirs)
			continue
		case otherapps.Unclear:
			p.Unclear = append(p.Unclear, theirs)
			continue
		}
		place := store.OtherPlace{ComicID: o.ID, Page: c.Page, Pages: c.Pages, Read: c.Read, At: c.At}
		if i, twice := at[o.ID]; twice { // the one they read last
			if was := places[i]; place.At.After(was.At) || place.At.Equal(was.At) && place.Read && !was.Read {
				places[i] = place
			}
			continue
		}
		at[o.ID] = len(places)
		places, found = append(places, place), append(found, o)
	}
	kept, was, err := s.Store.CheckOtherPlaces(places)
	if err != nil {
		return nil, nil, err
	}
	var bring []store.OtherPlace
	for i, o := range found {
		switch kept[i] {
		case store.KeptNewer:
			p.Newer++
			continue
		case store.KeptAhead:
			p.Ahead++
			continue
		}
		bring = append(bring, places[i])
		if hidden[o.ID] {
			p.Hidden++
			continue
		}
		page, pages := places[i].In(o.Pages)
		is := ImportedPlace{ComicID: o.ID, Series: o.Series[0], Number: o.Number, File: path.Base(o.Path), Read: places[i].Read, Page: page, Pages: pages}
		if !places[i].At.IsZero() {
			is.At = places[i].At.UnixMilli()
		}
		if was[i].Pages > 0 {
			is.WasPage, is.WasPages = &was[i].Page, was[i].Pages
		}
		p.Bring = append(p.Bring, is)
	}
	return p, bring, nil
}

// startsWith reports whether the comic id begins with the bytes that YACReader made
// hash of.
func (s *Server) startsWith(id, hash string) bool {
	path, err := s.resolveComicPath(id)
	if err != nil || incloud.Only(path) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha1.New()
	if _, err := io.Copy(h, io.LimitReader(f, otherapps.Hashed)); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == hash
}

// HandleImport handles POST /imports/places/{id}: brings in what the preview with
// that id showed, but for what was read here since.
func (s *Server) HandleImport(w http.ResponseWriter, r *http.Request) {
	s.plan.Lock()
	defer s.plan.Unlock()
	if s.plan.id == "" || s.plan.id != r.PathValue("id") {
		writeJSONError(w, http.StatusGone, "LCS no longer has this list. Choose the file again.")
		return
	}
	id, n, err := s.Store.PutOtherPlaces(s.plan.app, s.plan.places)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	log.Printf("import: %d reading places from %s", n, s.plan.app)
	s.plan.id, s.plan.places = "", nil
	writeJSON(w, map[string]any{"id": id, "brought": n})
}

// HandleImports handles GET /imports/places: what was brought in, newest first, and
// the comics folders with a YACReader library in them.
func (s *Server) HandleImports(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListPlaceImports()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, map[string]any{"imports": list, "yacreader_folders": s.yacReaderFolders()})
}

// HandleUndoImport handles DELETE /imports/places/{id}: the places from before are
// back, but for comics that were read since.
func (s *Server) HandleUndoImport(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	back, left, err := s.Store.UndoPlaceImport(id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "This was undone already, or is too long ago.")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, map[string]int{"back": back, "left": left})
}

const yacReaderFile = ".yacreaderlibrary/library.ydb"

func (s *Server) yacReaderFolders() []string {
	out := []string{}
	for _, dir := range s.comicDirs() {
		if store.RootOffline(dir) {
			continue
		}
		if fi, err := os.Stat(filepath.Join(dir, yacReaderFile)); err == nil && fi.Mode().IsRegular() {
			out = append(out, dir)
		}
	}
	return out
}

// ListedBook is a book of a reading list, and the comic of LCS that it is.
type ListedBook struct {
	Series string `json:"series"`
	Number string `json:"number"`
	Volume int    `json:"volume,omitempty"`
	Year   int    `json:"year,omitempty"`
	// have, missing, or unclear when more than one comic could be it: ComicID is
	// then the first of them.
	State      string `json:"state"`
	ComicID    string `json:"comic_id,omitempty"`
	ComicFile  string `json:"comic_file,omitempty"`
	ComicTitle string `json:"comic_series,omitempty"`
}

// HandleReadingList handles POST /lists/read with a ComicRack reading list (.cbl) as
// its body and ?name= its file name: its books, and which of them are in LCS. It
// keeps nothing.
func (s *Server) HandleReadingList(w http.ResponseWriter, r *http.Request) {
	list, err := otherapps.ReadList(r.Body, strings.ReplaceAll(r.URL.Query().Get("name"), `\`, "/"))
	if err != nil {
		writeTheirProblem(w, err)
		return
	}
	ours, err := s.Store.ListOurs()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	hidden, err := s.Store.HiddenComicIDs()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	index := otherapps.NewIndex(slices.DeleteFunc(ours, func(o otherapps.Ours) bool { return hidden[o.ID] }))
	var out struct {
		Name    string       `json:"name"`
		Have    int          `json:"have"`
		Missing int          `json:"missing"`
		Unclear int          `json:"unclear"`
		Books   []ListedBook `json:"books"`
	}
	out.Name = list.Name
	for _, b := range list.Books {
		k := ListedBook{Series: b.Series, Number: b.Number, Volume: b.Volume, Year: b.Year, State: "missing"}
		if k.Series == "" {
			k.Series = b.File
		}
		o, found := index.FindBook(b)
		switch found {
		case otherapps.One:
			k.State = "have"
			out.Have++
		case otherapps.Unclear:
			k.State = "unclear"
			out.Unclear++
		default:
			out.Missing++
		}
		if found != otherapps.None {
			k.ComicID, k.ComicFile, k.ComicTitle = o.ID, path.Base(o.Path), o.Series[0]
		}
		out.Books = append(out.Books, k)
	}
	writeJSON(w, out)
}

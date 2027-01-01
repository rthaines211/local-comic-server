package server

import (
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rthaines211/gutter-server/archive"
	"github.com/rthaines211/gutter-server/store"
)

// A picture of someone's own as the cover of a comic or a series. It is shown in the
// place of the one LCS makes, which stays as it is, so taking it away brings that back
// at once.

// pictureBytes is the most a picture can be that someone gives for a cover.
const pictureBytes = 60 << 20

// ownNote marks a picture that went through here already. Undo sends one again.
const ownNote = "lcs-own 1"

// HandlePutComicPicture handles PUT /comics/{id}/cover with a picture as its body.
// The answer has the picture it replaces, for Undo, null for none.
func (s *Server) HandlePutComicPicture(w http.ResponseWriter, r *http.Request) {
	s.putOwnCover(w, r, s.Store.SetComicCover)
}

// HandleDeleteComicPicture handles DELETE /comics/{id}/cover: the comic's own page
// again. The answer is as HandlePutComicPicture's.
func (s *Server) HandleDeleteComicPicture(w http.ResponseWriter, r *http.Request) {
	s.setOwnCover(w, r, s.Store.SetComicCover, nil)
}

// HandlePutSeriesPicture handles PUT /library/{id}/cover/picture, for a series.
func (s *Server) HandlePutSeriesPicture(w http.ResponseWriter, r *http.Request) {
	s.putOwnCover(w, r, s.Store.SetSeriesCover)
}

// HandleDeleteSeriesPicture handles DELETE /library/{id}/cover/picture.
func (s *Server) HandleDeleteSeriesPicture(w http.ResponseWriter, r *http.Request) {
	s.setOwnCover(w, r, s.Store.SetSeriesCover, nil)
}

func (s *Server) putOwnCover(w http.ResponseWriter, r *http.Request, set func(string, []byte) (*store.OwnCover, error)) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, pictureBytes))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "This picture is too large. Choose one under 60 MB.")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "The picture didn't arrive whole. Try again.")
		return
	}
	note, _ := splitNote(data)
	again := note == ownNote
	var small []byte
	var serr error
	err = archive.WithPicture(data, func(img image.Image) error {
		if b := img.Bounds(); again && b.Dx() <= coverWidth && !isStrip(b.Dx(), b.Dy()) {
			small = data
			return nil
		}
		small, serr = smallCover(img)
		return nil
	})
	if err == nil && serr == nil && turned(data) > 1 {
		err = archive.WithPicture(small, func(img image.Image) error {
			small, serr = smallCover(upside(img, turned(data)))
			return nil
		})
	}
	if err = errors.Join(err, serr); err != nil {
		log.Printf("cover: a picture of %d bytes: %v", len(data), err)
		writeJSONError(w, http.StatusUnprocessableEntity, "LCS can't open this picture. Try a JPEG or PNG.")
		return
	}
	if len(small) > 0 && &small[0] != &data[0] {
		small = withNote(small, ownNote)
	}
	s.setOwnCover(w, r, set, small)
}

func (s *Server) setOwnCover(w http.ResponseWriter, r *http.Request, set func(string, []byte) (*store.OwnCover, error), picture []byte) {
	was, err := set(r.PathValue("id"), picture)
	if errors.Is(err, store.ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "not in the library")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	var before []byte // base64 in the answer
	if was != nil {
		before = was.Picture
	}
	writeJSON(w, map[string]any{"was": before})
}

// serveOwnCover sends the cover someone gave, if there is one.
func serveOwnCover(w http.ResponseWriter, r *http.Request, c *store.OwnCover, err error) bool {
	if err != nil {
		log.Printf("cover: %v", err) // the usual one will do
	}
	if c == nil {
		return false
	}
	w.Header().Set("Content-Type", "image/jpeg")
	if keepFor(w, r, r.URL.Path, ownNote, strconv.FormatInt(c.At, 10)) {
		return true
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(c.Picture)))
	w.Write(c.Picture)
	return true
}

// ownSeriesCover is the cover someone gave a series, or gave the comic that its cover
// is from. A picture in the series' folder comes before its first comic.
func (s *Server) ownSeriesCover(id string) (*store.OwnCover, error) {
	if c, err := s.Store.SeriesCover(id); c != nil || err != nil {
		return c, err
	}
	sr, err := s.Store.GetSeries(id)
	if err != nil {
		return nil, nil // the caller says so
	}
	switch {
	case sr.ChosenCover != "":
		return s.Store.ComicCover(sr.ChosenCover)
	case sr.Cover == "" && sr.CoverPath != "":
		return s.Store.ComicCover(pathToID(filepath.ToSlash(sr.CoverPath)))
	}
	return nil, nil
}

// coverAddress is where a comic's cover is. One that someone gave has its time in
// there, because a device keeps the picture of an address.
func coverAddress(id string, own map[string]int64) string {
	at := "/comics/" + id + "/cover"
	if t := own[id]; t > 0 {
		at += "?v=" + strconv.FormatInt(t, 36)
	}
	return at
}

// turned is how a photo is to be turned, 1 to 8 as Exif counts, 1 for as it is.
func turned(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	for at := 2; at+4 <= len(data) && data[at] == 0xff && data[at+1] != 0xda; {
		n := int(binary.BigEndian.Uint16(data[at+2:]))
		if n < 2 || at+2+n > len(data) {
			return 1
		}
		if part := data[at+4 : at+2+n]; data[at+1] == 0xe1 && strings.HasPrefix(string(part), "Exif\x00\x00") {
			return turnedIn(part[6:])
		}
		at += 2 + n
	}
	return 1
}

func turnedIn(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if tiff[0] == 'I' {
		order = binary.LittleEndian
	}
	at := int(order.Uint32(tiff[4:]))
	if at < 8 || at+2 > len(tiff) {
		return 1
	}
	for i := range int(order.Uint16(tiff[at:])) {
		e := at + 2 + 12*i
		if e+12 > len(tiff) {
			return 1
		}
		if order.Uint16(tiff[e:]) == 0x0112 {
			if v := int(order.Uint16(tiff[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// upside turns a small picture as turned says.
func upside(img image.Image, how int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	size := image.Rect(0, 0, w, h)
	if how >= 5 {
		size = image.Rect(0, 0, h, w)
	}
	out := image.NewRGBA(size)
	for y := range h {
		for x := range w {
			tx, ty := x, y
			switch how {
			case 2:
				tx = w - 1 - x
			case 3:
				tx, ty = w-1-x, h-1-y
			case 4:
				ty = h - 1 - y
			case 5:
				tx, ty = y, x
			case 6:
				tx, ty = h-1-y, x
			case 7:
				tx, ty = h-1-y, w-1-x
			case 8:
				tx, ty = y, w-1-x
			}
			out.SetRGBA(tx, ty, src.RGBAAt(x, y))
		}
	}
	return out
}

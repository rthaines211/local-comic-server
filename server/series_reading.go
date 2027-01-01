package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

// HandlePutSeriesReading keeps the direction someone reads a series in, or its
// stars. The later of two wins whenever they arrive, and the answer is what holds
// now. Devices get it in /sync (with=reading).
func (s *Server) HandlePutSeriesReading(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Direction *string `json:"direction"`
		Stars     *int    `json:"stars"`
		At        int64   `json:"at"` // unix ms; 0 = now
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Direction == nil && req.Stars == nil {
		writeJSONError(w, http.StatusBadRequest, "direction or stars required")
		return
	}
	if req.Direction != nil && !slices.Contains([]string{"rtl", "ltr", ""}, *req.Direction) {
		writeJSONError(w, http.StatusBadRequest, "direction must be rtl, ltr or empty")
		return
	}
	if req.Stars != nil && (*req.Stars < 0 || *req.Stars > 5) {
		writeJSONError(w, http.StatusBadRequest, "stars must be 0 to 5")
		return
	}
	now, err := s.Store.SetSeriesReader(r.PathValue("id"), req.Direction, req.Stars, givenAt(r, req.At))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, now)
}

// givenAt is a device's time for something by our clock, or now.
func givenAt(r *http.Request, at int64) int64 {
	if at <= 0 {
		return time.Now().UnixMilli()
	}
	return at + clockOff(r)
}

// HandlePutRating gives a comic stars. 409: later ones are there.
func (s *Server) HandlePutRating(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stars   int   `json:"stars"`
		RatedAt int64 `json:"rated_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Stars < 0 || req.Stars > 5 {
		writeJSONError(w, http.StatusBadRequest, "stars must be 0 to 5")
		return
	}
	if req.RatedAt <= 0 {
		writeJSONError(w, http.StatusBadRequest, "rated_at required")
		return
	}
	err := s.Store.SetRating(store.Rating{ComicID: r.PathValue("id"), Stars: req.Stars, RatedAt: givenAt(r, req.RatedAt)})
	if errors.Is(err, store.ErrStaleWrite) {
		writeJSONError(w, http.StatusConflict, "later stars are there")
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// startingChoices are the settings a new device can be given, with their values.
// Zoom and the curl aren't among them: SpinRack asks for Pro there.
var startingChoices = map[string][]string{
	"reading_mode":      {"page", "scroll"},
	"reading_direction": {"ltr", "rtl"},
	"page_fit":          {"fitScreen", "fitWidth", "fitHeight"},
	"page_animation":    {"slide", "fade", "none"},
	"tap_zone_layout":   {"standard", "edge", "thumb", "disabled"},
}

// HandleGetStartingSettings tells what was chosen; a setting nobody chose isn't
// in the answer.
func (s *Server) HandleGetStartingSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.Store.StartingSettings()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, st)
}

// HandlePutStartingSettings takes all that is chosen; what isn't in it is as LCS
// has it. Devices that were here before keep what they have.
func (s *Server) HandlePutStartingSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	for name, value := range req {
		if can, ok := startingChoices[name]; !ok || value != "" && !slices.Contains(can, value) {
			writeJSONError(w, http.StatusBadRequest, "a new device can't start with "+name+" "+value)
			return
		}
	}
	st := store.StartingSettings{ReadingMode: req["reading_mode"], ReadingDirection: req["reading_direction"],
		PageFit: req["page_fit"], PageAnimation: req["page_animation"], TapZoneLayout: req["tap_zone_layout"]}
	if err := s.Store.SetStartingSettings(st, r.Header.Get("X-Device-ID")); err != nil {
		writeInternalError(w, err)
		return
	}
	writeJSON(w, st)
}

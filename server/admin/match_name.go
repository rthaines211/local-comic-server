package admin

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/rthaines211/gutter-server/store"
)

// bracketsRe is what a folder's name has beside the series': "(2016-2019)", "[Digital]".
var bracketsRe = regexp.MustCompile(`\s*[(\[][^)\]]*[)\]]`)

// offeredName is the name of a series' match when the series could take it: the folder
// "batman 2016 digital" is Batman. "" when there is nothing to offer.
func (a *Admin) offeredName(seriesID string) (string, error) {
	s, err := a.Store.GetSeries(seriesID)
	if err != nil {
		return "", err
	}
	e, err := a.Store.GetSeriesEnrichment(seriesID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	plain := strings.TrimSpace(bracketsRe.ReplaceAllString(s.Name, " "))
	if e.VolumeName == "" || e.VolumeName == s.Name || e.VolumeName == plain || store.NameTyped(s) {
		return "", nil
	}
	answered, err := a.Store.NameOffered(seriesID, e.VolumeName)
	if err != nil || answered {
		return "", err
	}
	return e.VolumeName, nil
}

// apiMatchName answers the offer of the match's own name: {"answer": "yes"}, "no" or,
// after a yes, "undo".
func (a *Admin) apiMatchName(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct{ Answer string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiError(w, http.StatusBadRequest, "invalid body")
		return
	}
	switch req.Answer {
	case "yes", "no":
		name, err := a.offeredName(id)
		if err != nil {
			apiFail(w, err)
			return
		}
		if name == "" {
			apiError(w, http.StatusConflict, "There is no other name to take.")
			return
		}
		if err := a.Store.AnswerNameOffer(id, name, req.Answer == "yes"); err != nil {
			apiFail(w, err)
			return
		}
	case "undo":
		if err := a.Store.TakeNameBack(id); errors.Is(err, store.ErrNotFound) {
			apiError(w, http.StatusConflict, "The series has another name by now.")
			return
		} else if err != nil {
			apiFail(w, err)
			return
		}
	default:
		apiError(w, http.StatusBadRequest, "invalid answer")
		return
	}
	if req.Answer != "no" { // the name is in each file, where that is turned on
		ids, err := a.Store.IssueIDsForSeries(id)
		if err == nil {
			err = a.Store.EnqueueWriteback(ids...)
		}
		if err != nil {
			log.Printf("match: %s: %v", id, err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

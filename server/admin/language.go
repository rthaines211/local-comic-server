package admin

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/rthaines211/gutter-server/metadata"
	"github.com/rthaines211/gutter-server/store"
)

// The language someone reads in decides which edition of a series is offered first, and
// taken when no person is asked. What is matched already stays.

func (a *Admin) apiLanguageGet(w http.ResponseWriter, r *http.Request) {
	apiJSON(w, map[string]any{"language": a.Store.Reads(), "languages": metadata.Languages})
}

func (a *Admin) apiLanguageSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Language *string `json:"language"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Language == nil {
		apiError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	code := *body.Language
	if code != "" && !metadata.KnownLanguage(code) {
		apiError(w, http.StatusBadRequest, "LCS can't look for editions in that language.")
		return
	}
	if a.Config != nil {
		if err := a.Config.SetReadingLanguage(code); err != nil {
			apiFail(w, err)
			return
		}
	}
	if code != a.Store.Reads() {
		a.Store.SetReads(code)
		if err := a.lookForEditions(); err != nil {
			apiFail(w, err)
			return
		}
	}
	a.apiLanguageGet(w, r)
}

// lookForEditions has the series that nobody decided about looked up once more.
func (a *Admin) lookForEditions() error {
	if a.Vine != nil {
		a.Vine.Kick() // it sees by itself that something changed for what waits in the Inbox
	}
	if a.matcher() == nil {
		return nil
	}
	all, err := a.Store.ListSeries()
	if err != nil {
		return err
	}
	for _, s := range all {
		m, err := a.Store.GetSeriesMatch(s.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue // it's matched anyway
		}
		if err != nil {
			return err
		}
		if m.State != store.MatchStateConfirmed && !m.DontMatch {
			a.MatchAgain(s.ID)
		}
	}
	return nil
}

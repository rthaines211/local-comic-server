package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/rthaines211/gutter-server/store"
)

// noted keeps what a series' match was before a person changes it (GET /changes).
func (a *Admin) noted(seriesID string, do func() error) error {
	return a.Store.NoteMatch(seriesID, a.matcher() != nil, false, do)
}

// matchingNow is how far a run with the matching data file is.
type matchingNow struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// countMatching starts counting a run over the series in todo. The step it returns
// is called as each begins, more than once when a person's decision came between.
func (a *Admin) countMatching(todo map[string]bool) (step func(id string)) {
	begun := map[string]bool{}
	a.matching.Store(&matchingNow{Total: len(todo)})
	return func(id string) {
		if todo[id] && !begun[id] {
			a.matching.Store(&matchingNow{Done: len(begun), Total: len(todo)})
			begun[id] = true
		}
	}
}

func (a *Admin) apiMatching(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	if m := a.matching.Load(); m != nil {
		out["matching"] = m
	}
	apiJSON(w, out)
}

// reviewExtras adds what the Inbox says beside its list.
func (a *Admin) reviewExtras(out map[string]any) error {
	if m := a.matching.Load(); m != nil {
		out["matching"] = m
	}
	aside, err := a.Store.ListSetAside(a.matcher() != nil)
	out["set_aside"] = len(aside)
	return err
}

// SetAsideItem is a series that a person said has no match.
type SetAsideItem struct {
	SeriesID      string `json:"series_id"`
	Name          string `json:"name"`
	Year          int    `json:"year"`
	IssueCount    int    `json:"issue_count"`
	LocalCoverURL string `json:"local_cover_url"`
	annual
}

// apiSetAside lists them. POST /review/{id}/reset puts one back in the queue.
func (a *Admin) apiSetAside(w http.ResponseWriter, r *http.Request) {
	if !a.matchingOn(w) {
		return
	}
	rows, err := a.Store.ListSetAside(a.matcher() != nil)
	if err != nil {
		apiFail(w, err)
		return
	}
	inside, err := a.annuals()
	if err != nil {
		apiFail(w, err)
		return
	}
	items := make([]SetAsideItem, 0, len(rows))
	for _, s := range rows {
		items = append(items, SetAsideItem{SeriesID: s.SeriesID, Name: s.Name, Year: s.Year, IssueCount: s.Issues,
			LocalCoverURL: "/library/" + s.SeriesID + "/cover", annual: inside(s.SeriesID)})
	}
	apiJSON(w, map[string]any{"count": len(items), "items": items})
}

type matchState struct {
	State string     `json:"state"` // store.MatchIs
	Match *VolumeHit `json:"match,omitempty"`
}

type changeItem struct {
	ID       int64  `json:"id"`
	At       int64  `json:"at"` // unix ms
	Kind     string `json:"kind"`
	ByLCS    bool   `json:"by_lcs,omitempty"`
	SeriesID string `json:"series_id,omitempty"`
	Name     string `json:"name,omitempty"`
	// Of a match.
	Was           *matchState `json:"was,omitempty"`
	Now           *matchState `json:"now,omitempty"`
	LocalCoverURL string      `json:"local_cover_url,omitempty"`
	// Of the details of several series.
	Series int               `json:"series,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`

	Undone  bool `json:"undone,omitempty"`
	CanUndo bool `json:"can_undo"`
}

func (a *Admin) apiChanges(w http.ResponseWriter, r *http.Request) {
	rows, err := a.Store.ListChanges(a.matcher() != nil)
	if err != nil {
		apiFail(w, err)
		return
	}
	state := func(m store.MatchIs) *matchState {
		out := &matchState{State: m.State}
		if m.VolumeID != "" {
			h := a.savedHit(store.MatchedSeries{Source: m.Source, VolumeID: m.VolumeID, VolumeName: m.Name, Publisher: m.Publisher, VolumeYear: m.Year})
			out.Match = &h
		}
		return out
	}
	items := make([]changeItem, 0, len(rows))
	for _, c := range rows {
		it := changeItem{ID: c.ID, At: c.At, Kind: "match", ByLCS: c.ByLCS, SeriesID: c.SeriesID, Name: c.SeriesName, Undone: c.Undone, CanUndo: c.CanUndo}
		if c.Details != nil {
			it.Kind, it.Series, it.Fields = "details", c.Details.Series, c.Details.Fields
		} else {
			it.Was, it.Now, it.LocalCoverURL = state(c.Was), state(c.Now), "/library/"+c.SeriesID+"/cover"
		}
		items = append(items, it)
	}
	apiJSON(w, map[string]any{"items": items})
}

func (a *Admin) apiUndoChange(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, http.StatusBadRequest, "invalid id")
		return
	}
	if a.Vine != nil {
		defer a.Vine.Hold()()
	}
	data := a.matcher() != nil
	series, err := a.Store.UndoChange(id, data, data && a.Vine != nil)
	switch {
	case errors.Is(err, store.ErrNotFound):
		apiError(w, http.StatusNotFound, "This change isn't in the list any more.")
		return
	case errors.Is(err, store.ErrChangedSince):
		apiError(w, http.StatusConflict, "This was changed again since, so there is nothing to take back here. Undo the later change first.")
		return
	case err != nil:
		apiFail(w, err)
		return
	}
	for _, id := range series {
		ids, err := a.Store.IssueIDsForSeries(id)
		if err != nil {
			apiFail(w, err)
			return
		}
		a.queueWriteback(ids)
	}
	if a.Vine != nil {
		a.Vine.Kick() // its details may still be to come
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"series_ids": series})
}

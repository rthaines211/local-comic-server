package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/store"
)

type smartFilterCondition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

type createSmartFilterRequest struct {
	Name       string                 `json:"name"`
	Icon       string                 `json:"icon"`
	Color      string                 `json:"color"`
	Conditions []smartFilterCondition `json:"conditions"`
	Match      string                 `json:"match"` // "all" or "any"; "" = all, or as it was
}

// readSmartFilter reads a list or a preview from r. It answers by itself, and
// returns false, when that can't be one: a rule that can never fit anything is
// refused with the reason, and which rule it is.
func readSmartFilter(w http.ResponseWriter, r *http.Request) (req createSmartFilterRequest, rules string, ok bool) {
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return req, "", false
	}
	if req.Match != "" && req.Match != store.MatchAll && req.Match != store.MatchAny {
		writeJSONError(w, http.StatusBadRequest, `match is "all" or "any"`)
		return req, "", false
	}
	req.Name = strings.TrimSpace(req.Name)
	for i, c := range req.Conditions {
		req.Conditions[i].Value = strings.TrimSpace(c.Value)
		if why := ruleProblem(c); why != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]any{"error": why, "rule": i})
			return req, "", false
		}
	}
	if req.Conditions == nil {
		req.Conditions = []smartFilterCondition{}
	}
	b, err := json.Marshal(req.Conditions)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid conditions")
		return req, "", false
	}
	return req, string(b), true
}

func (s *Server) HandleListSmartFilters(w http.ResponseWriter, r *http.Request) {
	filters, err := s.Store.ListSmartFilters()
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if filters == nil {
		filters = []store.SmartFilter{}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(filters)
}

func (s *Server) HandleCreateSmartFilter(w http.ResponseWriter, r *http.Request) {
	req, rules, ok := readSmartFilter(w, r)
	if !ok {
		return
	}
	if req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.Icon == "" {
		req.Icon = "filter_list"
	}
	if req.Color == "" {
		req.Color = "#64B5F6"
	}
	id, err := s.Store.CreateSmartFilter(req.Name, req.Icon, req.Color, rules, req.Match)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]int64{"id": id})
}

func (s *Server) HandleUpdateSmartFilter(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	req, rules, ok := readSmartFilter(w, r)
	if !ok {
		return
	}
	if req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := s.Store.UpdateSmartFilter(id, req.Name, req.Icon, req.Color, rules, req.Match); err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (s *Server) HandleDeleteSmartFilter(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	// The answer holds what is gone, for Undo.
	answer := map[string]any{"status": "ok"}
	if f, err := s.Store.GetSmartFilter(id); err == nil {
		answer["deleted"] = f
	}
	if err := s.Store.DeleteSmartFilter(id); err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(answer)
}

// HandleRestoreSmartFilter takes back a delete: the body is what it answered.
func (s *Server) HandleRestoreSmartFilter(w http.ResponseWriter, r *http.Request) {
	var f store.SmartFilter
	if err := json.NewDecoder(r.Body).Decode(&f); err != nil || f.ID <= 0 || f.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid list")
		return
	}
	// A rule from before LCS looked at them comes back as it was.
	if _, err := conditionsOf(f); err != nil || f.Match != "" && f.Match != store.MatchAll && f.Match != store.MatchAny {
		writeJSONError(w, http.StatusBadRequest, "invalid conditions")
		return
	}
	writeRestored(w, s.Store.RestoreSmartFilter(f))
}

// HandlePreviewSmartFilter counts the series that a list with these rules would
// have, without saving one.
func (s *Server) HandlePreviewSmartFilter(w http.ResponseWriter, r *http.Request) {
	req, rules, ok := readSmartFilter(w, r)
	if !ok {
		return
	}
	found, err := s.smartListSeries([]store.SmartFilter{{Conditions: rules, Match: req.Match}})
	if err != nil {
		writeInternalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]int{"count": len(found[0])})
}

func (s *Server) HandleSmartFilterSeries(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid id")
		return
	}
	sf, err := s.Store.GetSmartFilter(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "smart filter not found")
		return
	}

	conditions, err := conditionsOf(*sf)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "invalid filter conditions")
		return
	}

	library, err := s.ruledLibrary(aboutFileTypes(conditions))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	var result []LibrarySeriesResponse
	for _, series := range library {
		if !matchesConditions(series, conditions, sf.Match) {
			continue
		}
		if isGuest(r) {
			series.reading = store.SeriesReading{}
		}
		entry := libraryEntry(series.Series, series.extra, series.genres, series.reading.Read)
		entry.CreatedAt = series.CreatedAt.UTC().Format(time.RFC3339)
		entry.Started = series.reading.Started
		result = append(result, entry)
	}

	if result == nil {
		result = []LibrarySeriesResponse{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func conditionsOf(f store.SmartFilter) ([]smartFilterCondition, error) {
	var out []smartFilterCondition
	err := json.Unmarshal([]byte(f.Conditions), &out)
	return out, err
}

// smartListSeries gives for each list, by its id, the series in it as
// HandleSmartFilterSeries lists them.
func (s *Server) smartListSeries(lists []store.SmartFilter) (map[int][]string, error) {
	out := map[int][]string{}
	if len(lists) == 0 {
		return out, nil
	}
	kinds := false
	rules := make([][]smartFilterCondition, len(lists))
	for i, l := range lists {
		var err error
		if rules[i], err = conditionsOf(l); err != nil {
			rules[i] = []smartFilterCondition{{}} // which fits nothing
		}
		kinds = kinds || aboutFileTypes(rules[i])
	}
	library, err := s.ruledLibrary(kinds)
	if err != nil {
		return nil, err
	}
	for i, l := range lists {
		out[l.ID] = []string{}
		for _, sr := range library {
			if matchesConditions(sr, rules[i], l.Match) {
				out[l.ID] = append(out[l.ID], sr.ID)
			}
		}
	}
	return out, nil
}

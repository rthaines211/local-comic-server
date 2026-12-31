package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rthaines211/gutter-server/metadata"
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
	var req createSmartFilterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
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
	if req.Conditions == nil {
		req.Conditions = []smartFilterCondition{}
	}
	condJSON, err := json.Marshal(req.Conditions)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid conditions")
		return
	}
	id, err := s.Store.CreateSmartFilter(req.Name, req.Icon, req.Color, string(condJSON))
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
	var req createSmartFilterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Conditions == nil {
		req.Conditions = []smartFilterCondition{}
	}
	condJSON, err := json.Marshal(req.Conditions)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid conditions")
		return
	}
	if err := s.Store.UpdateSmartFilter(id, req.Name, req.Icon, req.Color, string(condJSON)); err != nil {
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
	if _, err := conditionsOf(f); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid conditions")
		return
	}
	writeRestored(w, s.Store.RestoreSmartFilter(f))
}

// HandlePreviewSmartFilter counts the series that a list with these rules would
// have, without saving one.
func (s *Server) HandlePreviewSmartFilter(w http.ResponseWriter, r *http.Request) {
	var req createSmartFilterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	rules, err := json.Marshal(req.Conditions)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid conditions")
		return
	}
	found, err := s.smartListSeries([]store.SmartFilter{{Conditions: string(rules)}})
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

	allSeries, err := s.Store.ListShownSeries()
	if err != nil {
		writeInternalError(w, err)
		return
	}

	extras := s.enrichmentExtras()
	var result []LibrarySeriesResponse
	for _, series := range allSeries {
		// What the Library shows and filters by.
		extra, ok := extras[series.ID]
		if ok {
			series = mergeSeries(series, extra)
		}
		readCount, started := s.readingState(series)
		genres, err := s.Store.ListSeriesGenres(series.ID)
		if err != nil || genres == nil {
			genres = []string{}
		}

		if !matchesConditions(series, computeStatus(series.IssueCount, readCount, started), genres, conditions) {
			continue
		}

		entry := libraryEntry(series, extra, genres, readCount)
		entry.CreatedAt = series.CreatedAt.UTC().Format(time.RFC3339)
		entry.Started = started
		result = append(result, entry)
	}

	sort.Slice(result, func(i, j int) bool {
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})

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
	series, err := s.Store.ListShownSeries()
	if err != nil {
		return nil, err
	}
	read, err := s.Store.SeriesReadings()
	if err != nil {
		return nil, err
	}
	extras := s.enrichmentExtras()
	ids := make([]string, len(series))
	for i := range series {
		if e, ok := extras[series[i].ID]; ok {
			series[i] = mergeSeries(series[i], e)
		}
		ids[i] = series[i].ID
	}
	genres, err := s.Store.ListGenresForSeries(ids)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(series, func(i, j int) bool {
		return strings.ToLower(series[i].Name) < strings.ToLower(series[j].Name)
	})
	for _, l := range lists {
		out[l.ID] = []string{}
		rules, err := conditionsOf(l)
		if err != nil {
			continue
		}
		for _, sr := range series {
			r := read[sr.ID]
			if matchesConditions(sr, computeStatus(sr.IssueCount, r.Read, r.Started), genres[sr.ID], rules) {
				out[l.ID] = append(out[l.ID], sr.ID)
			}
		}
	}
	return out, nil
}

func matchesConditions(series store.Series, status string, genres []string, conditions []smartFilterCondition) bool {
	for _, c := range conditions {
		if !matchCondition(series, status, genres, c) {
			return false
		}
	}
	return true
}

// anyOfSeparator stands between the names of an "any_of" rule: a publisher can
// have a comma in its name.
const anyOfSeparator = "|"

// matchCondition tests one rule. series is as the Library shows it
// (mergeSeries), status its computeStatus.
func matchCondition(series store.Series, status string, genres []string, c smartFilterCondition) bool {
	if c.Op == "any_of" {
		for _, v := range strings.Split(c.Value, anyOfSeparator) {
			if v = strings.TrimSpace(v); v != "" &&
				matchCondition(series, status, genres, smartFilterCondition{c.Field, "eq", v}) {
				return true
			}
		}
		return false
	}
	switch c.Field {
	case "status":
		return matchString(status, c.Op, statusValue(c.Value))
	case "issue_count":
		return matchInt(series.IssueCount, c.Op, c.Value)
	case "publisher":
		// A saved rule can have a spelling that LCS writes another way now.
		return matchPublisher(series.Publisher, c.Op, c.Value)
	case "genre":
		return matchGenre(genres, c.Op, c.Value)
	case "writer":
		return matchPeople(c.Op, c.Value, series.Writer)
	case "penciller":
		return matchPeople(c.Op, c.Value, series.Penciller)
	case "year":
		// 0 is a year nobody knows, not one long ago.
		if series.Year == 0 {
			return false
		}
		return matchInt(series.Year, c.Op, c.Value)
	case "date_added":
		return matchDateAdded(series, c.Op, c.Value)
	default:
		return false
	}
}

// computeStatus says what the app's sidebar says: a series with only a half
// read comic is in progress.
func computeStatus(issueCount, readCount int, started bool) string {
	if readCount == 0 && !started {
		return "unread"
	}
	if readCount >= issueCount && issueCount > 0 {
		return "completed"
	}
	return "in_progress"
}

func matchString(actual, op, expected string) bool {
	switch op {
	case "eq":
		return strings.EqualFold(actual, expected)
	case "neq":
		return !strings.EqualFold(actual, expected)
	case "contains":
		return strings.Contains(strings.ToLower(actual), strings.ToLower(expected))
	default:
		return false
	}
}

func matchPublisher(actual, op, value string) bool {
	one, canon := metadata.OnePublisher(actual), metadata.OnePublisher(value)
	if op == "neq" {
		return matchString(one, op, canon)
	}
	return matchString(actual, op, value) || matchString(one, op, value) || matchString(one, op, canon)
}

func matchInt(actual int, op, valueStr string) bool {
	expected, err := strconv.Atoi(strings.TrimSpace(valueStr))
	if err != nil {
		return false
	}
	switch op {
	case "eq":
		return actual == expected
	case "neq":
		return actual != expected
	case "gt":
		return actual > expected
	case "gte":
		return actual >= expected
	case "lt":
		return actual < expected
	case "lte":
		return actual <= expected
	default:
		return false
	}
}

// statusValue is the status a rule names. The Mac app let people type it, so
// a saved rule can say "In Progress" or "Read".
func statusValue(typed string) string {
	v := strings.ToLower(strings.TrimSpace(typed))
	v = strings.NewReplacer(" ", "_", "-", "_").Replace(v)
	if v == "read" {
		return "completed"
	}
	return v
}

// matchPeople tests a rule about writers or artists: line names some, separated
// by commas. A rule is about each person on it. It can also hold a whole line,
// because that was once the only way to find a series by several.
func matchPeople(op, value, line string) bool {
	value = strings.TrimSpace(store.PlainNames(value))
	if op == "neq" {
		return !matchPeople("eq", value, line)
	}
	if matchString(line, op, value) {
		return true
	}
	for _, name := range splitCreators(line) {
		if matchString(name, op, value) {
			return true
		}
	}
	return false
}

func matchGenre(genres []string, op, value string) bool {
	if op == "neq" {
		return !matchGenre(genres, "eq", value)
	}
	for _, g := range genres {
		if matchString(g, op, value) {
			return true
		}
	}
	return false
}

func matchDateAdded(series store.Series, op, valueStr string) bool {
	switch op {
	case "within_days":
		days, err := strconv.Atoi(strings.TrimSpace(valueStr))
		if err != nil || series.CreatedAt.Unix() <= 0 { // nobody knows when it came
			return false
		}
		// Not UpdatedAt: a scan or a new cover changes that. In days and not as a
		// Duration, which has no room for 300 years of them.
		return time.Since(series.CreatedAt).Hours()/24 <= float64(days)
	default:
		return false
	}
}
